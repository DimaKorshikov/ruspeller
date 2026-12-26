<div align="center">

<a href="https://rulemma.ru/">
  <img src="https://raw.githubusercontent.com/DimaKorshikov/ruspeller/v0.5.7/assets/cover.jpg" alt="ruspell — быстрый корректор русских опечаток, склеек и раскладки клавиатуры по принципу «не навреди»" width="900" />
</a>

<h1>ruspell</h1>

<p>Быстрый корректор русских опечаток, склеек и неверной раскладки клавиатуры по принципу «не навреди»<br />
Часть открытой экосистемы <a href="https://rulemma.ru/">rulemma.ru</a> · Go (stdlib, 0 зависимостей) · C-ABI (ABI=1) · Python (0 пакетов) · WASM · CLI</p>

<p>
  <a href="https://github.com/DimaKorshikov/ruspeller/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/DimaKorshikov/ruspeller/ci.yml?style=flat-square&label=CI" alt="CI" /></a>
  <a href="https://rulemma.ru/"><img src="https://img.shields.io/badge/website-rulemma.ru-C46542?style=flat-square" alt="Website rulemma.ru" /></a>
  <a href="https://pypi.org/project/ruspell/"><img src="https://img.shields.io/pypi/v/ruspell?style=flat-square&color=4F7D63&label=PyPI" alt="PyPI" /></a>
  <a href="https://pkg.go.dev/github.com/DimaKorshikov/ruspeller"><img src="https://img.shields.io/badge/pkg.go.dev-reference-4E7B99?style=flat-square" alt="Go Reference" /></a>
  <a href="https://github.com/DimaKorshikov/ruspeller/releases/tag/v0.5.7"><img src="https://img.shields.io/badge/release-v0.5.7-4F7D63?style=flat-square" alt="Release v0.5.7" /></a>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.23%2B-4E7B99?style=flat-square" alt="Go 1.23+" /></a>
  <a href="https://www.python.org/"><img src="https://img.shields.io/badge/Python-3.9%2B_(0_deps)-4E7B99?style=flat-square" alt="Python 3.9+" /></a>
  <a href="https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/LICENSE"><img src="https://img.shields.io/badge/Code-MIT-2E3538?style=flat-square" alt="Code License MIT" /></a>
  <a href="https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/THIRD_PARTY_LICENSES"><img src="https://img.shields.io/badge/Model-CC%20BY--SA%203.0-6E7470?style=flat-square" alt="Model Data CC BY-SA 3.0" /></a>
</p>

<p>
  <a href="https://rulemma.ru/">Сайт rulemma.ru</a> ·
  <a href="https://rulemma.ru/tools/">Онлайн-инструменты</a> ·
  <a href="https://rulemma.ru/api/">HTTP API</a> ·
  <a href="#архитектура-конвейера">Архитектура</a> ·
  <a href="#сравнение-с-конкурентами-и-бенчмарк">Бенчмарк</a> ·
  <a href="#быстрый-старт">Быстрый старт</a> ·
  <a href="#примеры-и-colab">Примеры и Colab</a> ·
  <a href="https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/ROADMAP.md">Дорожная карта</a> ·
  <a href="https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/CHANGELOG.md">Changelog</a>
</p>

<p><sub>43.4 МиБ RSS после загрузки · RUSpellRU F1 62.0% (P 85.8%, порча 0.081%) · MultidomainGold F1 51.6% (порча 0.254%) · RuSpellGold F1 55.8% · 184 593 слова/с (1 поток Go) · WASM thin 953.9 КиБ gzip</sub></p>

</div>

---

## Зачем появилась эта библиотека

Открытые корректоры русского языка обычно распадаются на две крайности. Классические словарные решения в нашем замере (`Hunspell`, `symspellpy`, `pyspellchecker`) портят от 2.2% до 24.8% изначально правильных слов на `RUSpellRU` и от 3.9% до 26.4% на `MultidomainGold` — особенно на брендах, сокращениях, составных терминах и слитных фразах (`autocorrect` — 1.5% / 2.0%). Ещё один популярный инструмент, `JamSpell`, на Python 3.12 не собирается из-за ошибки SWIG, поэтому ниже для него приведён только опубликованный ориентир F1 из статьи SAGE. Нейросетевые трансформеры (`AI Forever SAGE`) и облачные API (`Яндекс.Спеллер`) дают высокое качество, но требуют GPU и сотен мегабайт весов либо упираются в сетевые задержки, суточные квоты и невозможность подключить собственный словарь брендов.

`ruspell` закрывает свободную нишу между ними: локальный корректор на чистом Go без внешних зависимостей, построенный по принципу «не навреди» (приоритет точности над рискованными правками). В поиске, каталогах и аналитике одна ложная замена правильного слова (`купить макита` → `купить макета`, `15000 руб` → `15000 рыб`, `автомойка` → `авто мойка`) обходится дороже, чем пропуск редкой опечатки.

| Задача | Типичная ошибка без защиты слов | ruspell 0.5.7 |
|---|---|---|
| Раскладка EN↔RU и коды моделей | не чинится, ломает `ctk 496`/`lfh 0327`/`hjr 3 ff s h`/`o'stin`/`tp-cd`/`xtr`/`cvt`/`logitech mx keys s`/`<span` | `gj;fkeqcnf` → пожалуйста, `Tdutybq` → Евгений, `yjdsqujl` → новый год, `rnjnj` → кто-то, защита `ctk 496`, `lfh 0327`, `hjr 3 ff s h`, `tp-cd 18/70-c`, `, xtr, deore xt`, `cvt fe`, `o'stin`, `logitech mx keys s`, `<span>` |
| Опечатки, перестановки и удвоения | `проволка` → проводка, `макасины` → магазины, пропускает `скороводка`, `утинный`, `инфрокрасный` | `проволка` → проволока, `макасины` → мокасины, `скороводка` → сковородка, `утинный` → утиный, `бируша` → беруши, `инфрокрасный` → инфракрасный |
| Склейки и дефисы | `ктото` → «киото», `полулитром` → `полу-литром`, режет `сверхдоходы`, `правозащиту`, `инвестрешения`, `инвестстандарту`, `безвиз` | `купитьтелефон` → купить телефон, защита слитных `сверхдоходы`, `сверхвыручка`, `правозащиту`, `инвестрешения`, `инвестстандарту`, `безвиз`, `здоровьесбережения`, `полулитром` |
| Разорванные слова и повторы | портит `по п. 2` → `поп. 2`, `до н. э.` → `дон. э.`, `но т.к.` → `нот.к.`, `42 Вт*ч или` → `чили`, `от слёживания` → `отслеживания` | `в ме сте` → вместе, `жизн ь` → жизнь, `е щё` → ещё, защита `по п. 2`, `до н. э.`, `но т.к.`, `дом на м. Сокольники`, `размер м и л`, `что б`, `42 Вт*ч или`, `от слёживания`; чистый `FindRepeatWords` |
| Контекст по биграммам | не различает падежи и числовые единицы | `лампа 60 ват` → 60 ватт (`in_vocab=true`, сохраняет `купить вату`), `много фотографи` → фотографий |
| Бренды, названия в кавычках, аббревиатуры | `электросамокате` → электросамоката, `востребованнее` → востребованные, `сбитии` → сбит, `дубак` → дубае, `алабая` → слабая, `вузов` → вызов | защищает `электросамокате`, `востребованнее`, `сбитии`, `хотелки`, `дубак`, `акиты`, `условки`, `ответка`, `кран-буксы`, `алабая`, `положенца`, `флисовая`, `блэкауте`, `вузов`, `«Алтима»`, `U+2011` |
| Ресурсы и установка (Go / Python / WASM) | 31.9–513.4 МиБ пик RSS (измеренные конкуренты), сложная сборка C++/SWIG | 81.7 МиБ пик RSS (43.4 МиБ после загрузки), `pip install ruspell` (5 готовых колёс без Go), пакетный `fix_batch`, WASM thin 953.9 КиБ gzip |

---

<a id="архитектура-конвейера"></a>

## Архитектура конвейера

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/DimaKorshikov/ruspeller/v0.5.7/assets/pipeline-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/DimaKorshikov/ruspeller/v0.5.7/assets/pipeline-light.svg" />
    <img src="https://raw.githubusercontent.com/DimaKorshikov/ruspeller/v0.5.7/assets/pipeline-light.svg" alt="Архитектура конвейера ruspell 0.5.7: защитный слой, раскладка EN↔RU, сегментация склеек и контекстные биграммы" width="960" />
  </picture>
</p>

Вместо одного смешанного словаря `ruspell` разделяет модель ([model/manifest.json](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/model/manifest.json)) на четыре согласованных слоя общим объёмом 4.83 МиБ на диске:

1. **Слой кандидатов и частот (`unigrams.tsv.gz`, 65 000 форм, 302 КиБ)** — квантованные агрегированные частоты письменной русской речи (61 дискретный логарифмический уровень от 2 до 10 000 000), проверенные по каноническому словарю без сырых текстов и без частых опечаток вроде `манитор`, `аккамулятор`, `инфрокрасный` или `макасины` (добавлены обиходные `мокасины*`, `деним`/`денима`, `трансформер` и недостающие падежи `стике`/`стику`/`стикам`). Индексируется с помощью префиксного SymSpell и Bloom-фильтра в плоской байтовой арене без указателей для сборщика мусора.
2. **Слой защитных валидных форм (`valid_words.fc.gz`, 3 000 827 форм, 1.75 МиБ)** — чистые канонические обычные и дефисные формы OpenCorpora (без тегов `Erro`/`Dist` и без ошибочных дефисных `полу-литра/у/ом/е`; из `Abbr` отобраны строго проверенные склоняемые существительные вроде `вузов`, `загсов`, `гостов`, всего 3 065 827 известных форм вместе с униграммами), дополненные современной лексикой 2018–2026 из `rulemma` (`2026.12.15`, `9 230` форм с учётом дефисных `кран-букса*`, всего `9 439` форм вместе с `209` уникальными встроенными техническими формами: `флис`, `флисовый`, `флизелин`, `трансформер`, `буддлея`, `катальпа`, `кордилина`, `пилея`, `приспособа`, `калимба`, `хойя`, `мист`, `биотин`, `пробиотики`, `деним`), сложными и сложносокращёнными словами (`сверхдоходы`, `правозащита`, `инвестрешение`, `инвестпрограмма`, `инвесткомпания`, `инвестфонд`, `инвестклимат`, `инвестбанк`, `инвестпортфель`, `безвиз`, `здоровьесбережение`, `семьесбережение`, `медуниверситета`, `травмпункт`, `медвуз`, `ветклиника`, `онкоцентр`, `кардиоцентр`), полными косвенными падежами технических терминов (`электросамокате`/`электросамокатах`, `паделе`, `кушоне`, `шоппере`, `хелате`, `молде`, `трегере`), сравнительными степенями на `-ннее` (`востребованнее`, `сбалансированнее`, `выраженнее`, `осмысленнее`, `продуманнее`, `взвешеннее`), обиходно-разговорными, новостными формами и публичными именами/фамилиями строго вне униграмм (`сбитии`, `ответка`, `хотелки`, `акиты`, `условки`, `дубак`, `алабай`, `положенец`, `блэкауте`, `воздухан`, `подтоплений`, `слёживание`, `полулитром`, `начос`, `поке`, `пеленальный`, `малат`, `глицинат`, `додавить`, `росатом`, `берцы`, `крабики`, `топпинг`, `втирка`, `мультиметра`, `кодить`, `продакт`, `фитинговые`, `задвоить`, `акционный`, `ритейлеры`, `небыстро`, `ревью`, `секонде`, `никола`, `лепс`, `ямаль`, `навка`, `роднина`, `беглов`, `кличко`, `умеров`, `гади`, `филиппо`, `тимати`), единицами СИ/IT и стандартными сокращениями (`руб`, `тыс`, `млн`, `шт`, `гост`, `ндс`, `пвх`, `ушм`, `мфу`, `узо`, `бад`, `пгу`, `впн`, `усб`, `пвз`, `чпу`). В памяти занимает около 11.5 МиБ в 48-битной таблице без указателей; дополнительно слой без отдельного постоянного индекса модели помогает исправлять проверенные русские орфографические удвоения согласных (`расспродаже` → `распродаже`, `бешенно` → `бешено`, `гусинный` → `гусиный`, `магичесское` → `магическое`, `ответственнен` → `ответственен`).
3. **Контекстный биграммный слой (`bigrams.tsv.gz`, 500 000 пар, 2.78 МиБ)** — квантованные на ту же 64-уровневую сетку пары проверенных русских слов, однобуквенных служебных слов (`в`, `с`, `к`, `и`) и обобщённого числового маркера `<num>` (для единиц вроде `60 ватт` или `10 фотографий`). Данные хранятся в плоских срезах по 5 байт на пару слов (~2.75 МиБ в памяти); поиск работает без выделений памяти, а измеренная доля ложных совпадений — 0 из 100 000.
4. **Манифест целостности (`manifest.json`, `schema_version = 1`)** — версия модели (`2026.12.13`), минимальная версия движка (`0.2.0`), точные счётчики, SHA-256, сетка квантования и лицензионная атрибуция ([THIRD_PARTY_LICENSES](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/THIRD_PARTY_LICENSES), [model/LICENSE](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/model/LICENSE)). Загрузка проверяет все контрольные суммы и лимиты памяти (`ErrModelLimitExceeded`), а движок `v0.5.7` сохраняет обратную совместимость со старыми моделями `v0.1.x` без биграмм.

---

<a id="сравнение-с-конкурентами-и-бенчмарк"></a>

## Сравнение с конкурентами и бенчмарк

Сравнение выполнено воспроизводимым скриптом [benchmarks/compare_models.py](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/benchmarks/compare_models.py) в изолированных подпроцессах с единым пословным оценщиком `v2.0` на открытых ручных наборах AI Forever SAGE (`RUSpellRU test`, 2 008 пар; `MultidomainGold test`, 4 107 пар, 7 доменов) и историческом срезе `RuSpellGold` (1 711 пар, 100% входит в `MultidomainGold`). Среда: Linux x86_64, AMD Ryzen 9 5950X, Go 1.23.4 (`GOMAXPROCS=1`), Python 3.12.3.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/DimaKorshikov/ruspeller/v0.5.7/assets/benchmark-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/DimaKorshikov/ruspeller/v0.5.7/assets/benchmark-light.svg" />
    <img src="https://raw.githubusercontent.com/DimaKorshikov/ruspeller/v0.5.7/assets/benchmark-light.svg" alt="Бенчмарк ruspell 0.5.7 против Hunspell, symspellpy, LookupCompound, autocorrect и pyspellchecker" width="960" />
  </picture>
</p>

| Движок | RUSpellRU F1 | Multi F1 | Порча чистых слов* | Пик RSS | Скорость (слов/с)‡ |
|---|---:|---:|---:|---:|---:|
| **ruspell 0.5.7 (Safe, Go)** | 62.0% | 51.6% | 0.08% / 0.25% | 81.7 МиБ† | 184 593 |
| ruspell 0.5.7 (Balanced, Go) | 60.6% | 47.5% | 0.29% / 0.68% | 83.4 МиБ† | 197 253 |
| Hunspell (spylls + LibreOffice ru_RU) ‡ | 31.1% | 27.3% | 2.15% / 3.92% | 144.8 МиБ | 137 |
| symspellpy 6.10 (ru_50k) ‡ | 29.5% | 13.4% | 8.45% / 9.46% | 128.7 МиБ | 70 664 |
| symspellpy 6.10 (униграммы ruspell) | 27.4% | 15.0% | 7.88% / 8.48% | 141.9 МиБ | 77 522 |
| autocorrect 2.6.1 (ru) ‡ | 21.5% | 28.7% | 1.47% / 1.99% | 513.4 МиБ | 761 |
| pyspellchecker 0.9.1 (ru) ‡ | 17.1% | — | 14.97% / — | 31.9 МиБ | 31 |
| symspellpy LookupCompound (модель ruspell) | 13.5% | 6.2% | 24.79% / 26.37% | 219.2 МиБ | 1 651 |
| No-Op (оставить ввод) ‡ | 0.0% | 0.0% | 0.00% / 0.00% | 29.1 МиБ | — |

<sub>*Порча чистых слов (`Broken Rate`) указана парой «RUSpellRU / MultidomainGold» — это доля изначально правильных исходных слов, которые движок исказил (`0..100%`, лишние вставки считаются отдельно).<br />†Установившийся RSS ruspell после загрузки всей 4-слойной модели: `Safe` — 43.4 МиБ (43.39 МиБ, живой HeapAlloc 36.4 МиБ, 6 453 объекта), `Balanced` — 42.5 МиБ (42.49 МиБ, живой HeapAlloc 36.4 МиБ, 6 451 объект). Пик RSS измеряется по `VmHWM` за всё время работы подпроцесса (включая загрузку входного корпуса и сборку индекса; для `Safe` — 81.67 МиБ, для `Balanced` — 83.41 МиБ).<br />‡Обе конфигурации `ruspell 0.5.7`, 5-шаговая абляция, стенд раскладки и обе конфигурации `symspellpy` на модели `ruspell` измерены заново 2026-12-26 (`ruspell 0.5.7 Safe` — 184 593 слова/с, шаг 5 полного конвейера — 197 282 слова/с, `Balanced` — 197 253 слова/с, `FixLayout` — 678 696 слов/с). Четыре неизменённые внешние Python-конфигурации (`Hunspell`, `symspellpy ru_50k`, `autocorrect`, `pyspellchecker`) и контрольный `No-Op`, отмеченные `‡`, перенесены из прогона 2026-12-10 через `--reuse-rivals` с проверкой `cache_fingerprint` (версий пакетов и SHA-256 словарей для внешних библиотек, версии Python для `No-Op`, а также SHA-256 датасетов; см. примечание 5 ниже).<br />JamSpell (C++/SWIG): исторический статус среды — на Python 3.12 сборка падает на `SWIG AssertionError`; опубликованный ориентир из статьи SAGE — RUSpellRU F1 36.9%, MultidomainGold F1 28.0%.</sub>

**Поэтапный разбор вклада каждого слоя (`ProfileSafe`, одинаковые входные данные):**

| Конфигурация | RUSpellRU P / R / F1 | Порча (RU) | Multi P / R / F1 | Порча (Multi) |
|---|---:|---:|---:|---:|
| 1. Только униграммы (`v0.1.x` режим) | 78.7 / 33.7 / 47.2% | 0.08% | 68.7 / 31.5 / 43.2% | 0.22% |
| 2. + Биграммный реранкинг опечаток | 79.4 / 34.3 / 47.9% | 0.08% | 69.7 / 32.2 / 44.0% | 0.22% |
| 3. + Разделение склеек и дефисы (`1→2`) | 84.6 / 47.2 / 60.6% | 0.08% | 74.0 / 38.4 / 50.5% | 0.23% |
| 4. + Склейка разорванных слов (`2→1`, `3→1`) | 85.8 / 48.6 / 62.0% | 0.08% | 74.1 / 39.5 / 51.6% | 0.25% |
| **5. + Контекстная правка редких слов (полный `0.5.7`)** | **85.8 / 48.6 / 62.0%** | **0.08%** | **74.1 / 39.5 / 51.6%** | **0.25%** |

**Дополнительный контроль (обезличенный 4-доменный набор, раскладка, Python и WebAssembly):**
- **обезличенный проверочный набор из 617 строк по 4 доменам (новости, коммерческие запросы, теги каталогов, поисковые фразы; все строки вычитаны построчно, внешний белый список брендов не подключался):** `ruspell 0.5.7 (Safe)` сохраняет рекордный F1 56.8% (против 56.5% в `v0.5.0`, 49.5% в `v0.4.0`/`v0.4.1` и 32.4% в `v0.3.0`; ближайший конкурент `autocorrect` — 7.9%, `Hunspell` — 5.7%), точность 44.4% при полноте 78.7%, порча чистых слов по 4 доменам — 1.69% (0 из 1 555 слов в чистых новостях, 0.00%), а исправление реальных ошибок раскладки — 96.4%;
- контрольный набор `tests/golden/golden_layout.tsv`: `EN→RU` 22/22 (100.0%), консервативный `RU→EN` 4/4 (100.0%); отложенный срез: `EN→RU` 46/60 (76.7%, осознанный отказ от несловарного угадывания токенов со знаками пунктуации ради защиты `"Greige`, `<str`, `nbsp;The`, `o'stin`, `b.well`, `dr.joys`, `result.jpg"`), консервативный `RU→EN` 1/20 (5.0%);
- **только `FixLayout`** на 2 020 чистых строках: изменено 0 строк (0.000%, верхняя 95%-я граница Clopper-Pearson 0.148%), скорость 678 696 слов/с;
- **полный `Fix` (`Safe`)** на тех же 2 020 чистых строках (42 965 токенов оценщика): **104/42 965 (0.242%)** (против 0.244% в `v0.5.3`–`v0.5.5`, 0.247% в `v0.5.2`, 0.249% в `v0.5.0`, 0.254% в `v0.4.2`, 0.398% в `v0.4.1` и 0.479% в `v0.3.0`);
- **Python `fix_batch` (`ctypes`, `v0.5.7`, модель `2026.12.13`, 50 000 строк / 1 171 435 слов из открытых наборов `RUSpellRU` + `MultidomainGold`):** 755 794 слова/с (32 259 строк/с при `chunk_size=8192`) и `fix_layout_batch` (`chunk_size=16384`) — 2 408 619 слов/с; готовые платформенные колёса PyPI (`manylinux_2_28_{x86_64,aarch64}`, `macosx_11_0_{arm64,x86_64}`, `win_amd64` со статическим `libgcc` и нативным Win32 FLS без `libwinpthread-1.dll`) проверяются в CI на чистых раннерах без Go;
- **WebAssembly в браузере (Chromium, `v0.5.7`, модель `2026.12.13`, два отдельных замера):** в выделенном Web Worker (1× CPU, максимальная задержка кадра UI ≤ 16.8 мс) `ruspell-thin.wasm` (953.9 КиБ gzip-9) стартует за 26.3 мс при 25.9 МиБ линейной памяти WASM (p50 вызова 0.2 мс), облегчённый `ruspell-core.wasm` + `unigrams.tsv.gz` (1.44 МиБ по сети) стартует за 22.0 мс и загружает словарь за 1.53 с при 118.2 МиБ линейной памяти (p50 0.2 мс), а `ruspell-core.wasm` + полная 4-слойная модель (5.98 МиБ суммарно по сети; сама модель — 4.83 МиБ) стартует за 20.7 мс и загружается за 7.75 с при 222.2 МиБ (p50 0.2 мс); в отдельном прямом запуске при замедлении процессора в 4 раза (`390×844`) `thin` стартует за 72.3 мс (25.9 МиБ, p50 0.8 мс), а `core + unigrams` стартует за 78.9 мс и загружается за 7.45 с (118.2 МиБ линейной памяти WASM, p50 1.0 мс).

Полные таблицы с исходными счётчиками, очищенный срез `RUSpellRU` без пересечения с `train` (2 004 пары), срез `RuSpellGold` (55.82% F1 и 0.231% порчи в `Safe`), контрольные суммы SHA-256 датасетов и внешние ориентиры (`Яндекс.Спеллер`, `SAGE FredT5`, `GPT-4`) лежат в [benchmarks/RESULTS.md](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/benchmarks/RESULTS.md) и [benchmarks/results.json](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/benchmarks/results.json).

### Открытые оговорки по методике замера

1. **Протокол оценки (`v2.0`).** Для всех локальных участников применяется единый пословный оценщик (без штрафа за пунктуацию, регистр и `ё→е`, с независимой оценкой соседних 1-к-1 замен и раздельным учётом испорченных правильных слов и лишних вставок). Эти числа нельзя напрямую смешивать с опубликованными таблицами `ERRANT Spell` из статьи EACL 2024 для нейросетей (`SAGE FredT5`, `GPT-4`).
2. **Пересечения наборов.** Все 1 711 пар `RuSpellGold` (100.0%) входят в `MultidomainGold` (4 107 пар), поэтому `RuSpellGold` вынесен отдельно и не усредняется с `MultidomainGold`. В исходном `RUSpellRU` одна тестовая пара совпадает с `train` и три дублируются — очищенный срез (2 004 пары) публикуется рядом с полным.
3. **Границы биграммного контекста.** `ruspell` сознательно правит уже валидные слова по контексту только для редких форм вне верхних униграмм с пропуском удвоенной согласной и исключительно при числовом контексте (`60 ват` → `60 ватт`) либо двустороннем биграммном подтверждении (`драгоценный метал и камень` → `драгоценный металл и камень`, при 0 новых ложных правок на чистом корпусе и сохранении `В соре нашли старую монету`, `Пустая сума для хлеба висела на крюке.`, `Мы знали, что технологи придут завтра.`). Грамматические омофоны (`не`/`ни`, `тся`/`ться`) и телеграфные доменные сокращения (`метал корпусе`) лучше закрывать нейросетью или доменными правилами `WithOverrides`.
4. **Настройка порогов.** Границы модели ошибок, биграмм и разделения текста подбирались строго на обучающей части `RUSpellRU train` (2 000 пар) и собственном чистом доменном наборе (`tests/golden/golden_domain_clean.tsv`); тестовые наборы использовались только для контрольного замера.
5. **Сравнение скорости.** Время запуска с нуля, расход памяти (RSS) и скорость конкурентов на чистом Python (`spylls`, `pyspellchecker`, `autocorrect`) измерены строго в одном потоке на первых 250 предложениях. Абсолютные `слов/с` и время старта зависят от железа и фоновой нагрузки CPU на общем сервере: релизный прогон `ruspell 0.5.7` выполнен 2026-12-26 через `--reuse-rivals`, дав `184 593` слова/с для `ruspell 0.5.7 Safe` (шаг 5 полного конвейера — `197 282` слова/с, `Balanced` — `197 253` слова/с, `FixLayout` — `678 696` слов/с), `77 522` у `symspellpy` (на униграммах `ruspell`) и `1 651` у `LookupCompound`, тогда как четыре неизменённые внешние Python-конфигурации (`Hunspell`, `symspellpy ru_50k`, `autocorrect`, `pyspellchecker`, с подтверждёнными версиями и SHA-256 словарей) и контрольный `No-Op` (версия Python) перенесены из прогона 2026-12-10 (`70 664` у `symspellpy ru_50k`, `761` у `autocorrect`, `137` у `Hunspell`, `31` у `pyspellchecker`).

### Когда лучше взять SAGE или Яндекс.Спеллер

- Берите [ai-forever/sage](https://github.com/ai-forever/sage) (`fredt5-distilled-95m`), если нужен глубокий разбор омофонов, стилистики и пунктуации в длинных текстах, а в инфраструктуре есть GPU.
- Берите Яндекс.Спеллер, если нужен готовый облачный сервис без собственной инфраструктуры и вы укладываетесь в суточные лимиты и условия лицензии.
- Берите **ruspell**, если нужен быстрый локальный корректор на CPU без сети и GPU, с памятью около 43 МиБ, починкой раскладки и склеек, защитой брендов и потоковым CLI.

---

<a id="быстрый-старт"></a>

## Быстрый старт: Python, Go, C-ABI, WASM и CLI

### Python (`pip install ruspell`, 0 сторонних пакетов)

Установка готового платформенного колеса (Linux `x86_64`/`aarch64`, macOS 11+ Apple Silicon / Intel, Windows `win_amd64` — компилятор Go не требуется; шаблон рецепта для `conda-forge` лежит в [packaging/conda-forge](https://github.com/DimaKorshikov/ruspeller/tree/v0.5.7/packaging/conda-forge)):

```bash
pip install ruspell
```

```python
from ruspell import RuSpell

with RuSpell(min_version="0.5.7", strict_version=True) as base:
    # Подключение доменного белого списка и словаря замен без копирования 43.4 МиБ модели
    with base.with_whitelist(["макита", "сяоми"]).with_overrides({"ушм": "болгарка"}) as sp:
        print(sp.fix("ghbdtn, купитьтелефон и ушм макита 60 ват"))
        # привет, купить телефон и болгарка макита 60 ватт

        # Пакетная обработка в параллельных горутинах Go
        fixed = sp.fix_batch(["купитьтелефон", "проволка стальная", "макасины для девочки"], chunk_size=8192)

        # Потоковая обработка больших TSV-файлов целиком в Go
        stats = sp.fix_tsv("queries.tsv", "fixed.tsv", col=1, workers=4)
```

> **Защита от `os.fork()`:** нативная библиотека Go запускает фоновые системные потоки при первой загрузке. При вызове после `os.fork()` клиент сразу выдаст понятный `RuntimeError` вместо зависания — для многопроцессности используйте `multiprocessing.get_context("spawn")` или создавайте `RuSpell()` уже в дочернем процессе.

### Go (`stdlib`, 0 зависимостей)

```bash
go get github.com/DimaKorshikov/ruspeller@v0.5.7
```

```go
package main

import (
	"fmt"
	"log"

	"github.com/DimaKorshikov/ruspeller"
)

func main() {
	// Загрузка 4-слойной модели (униграммы, защитные формы, 500k биграмм, проверка SHA-256)
	base, err := ruspell.Load("model")
	if err != nil {
		log.Fatalf("load model: %v", err)
	}

	// Подключение доменного белого списка брендов и точечных замен без копирования памяти
	// (также доступны WithWhitelistFile/WithWhitelistBytes и WithOverridesFile/WithOverridesBytes для plain/gzip)
	eng := base.
		WithWhitelist("макита", "сяоми").
		WithOverrides(map[string]string{"ушм": "болгарка"})

	fmt.Println(eng.Fix("ghbdtn, хочу купитьтелефон и лампа 60 ват!"))
	// привет, хочу купить телефон и лампа 60 ватт!

	fmt.Println(eng.Fix("вообщем ктото в ме сте с нами изза дождя"))
	// в общем кто-то вместе с нами из-за дождя

	fmt.Println(eng.Fix("купить макита и ушм по цене 15000 руб"))
	// купить макита и болгарка по цене 15000 руб

	// Структурированная проверка с координатами, типами правок и признаком словарности (in_vocab)
	res := eng.Check("купитьтелефон и лампа 60 ват")
	for _, c := range res.Corrections {
		fmt.Printf("%s -> %s (kind=%s, in_vocab=%v, pos=%d, len=%d, conf=%.2f)\n",
			c.Word, c.Corrected, c.Kind, c.InVocab, c.Pos, c.Len, c.Confidence)
	}
	fmt.Println("InVocab(фитинговых):", eng.InVocab("фитинговых")) // true
}
```

### Стабильный C-ABI (`capi/libruspell.h`) и WebAssembly (`cmd/ruspell-wasm`)

- **C-ABI (`ABI=1`):** публичный заголовок [capi/libruspell.h](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/capi/libruspell.h) принимает явные длины буферов `(ptr, len)` (без потери встроенных нулевых байтов `\0`), освобождает память через `ruspell_free_str()` и проверяется тестом настоящего C-потребителя (`make test-capi`).
- **WebAssembly:** `make build-wasm` собирает два профиля — `bin/ruspell-thin.wasm` (`953.9 КиБ` gzip-9, раскладка и защита слов) и `bin/ruspell-core.wasm` (`1.14 МиБ` gzip-9, загрузка таблиц по запросу в Web Worker — от облегчённого `unigrams.tsv.gz` до полной 4-слойной модели `2026.12.13`). Подробнее в [cmd/ruspell-wasm/README.md](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/cmd/ruspell-wasm/README.md).

### Потоковый CLI (`cmd/ruspell`)

Сборка бинарного файла `bin/ruspell` (или запуск через `go run ./cmd/ruspell`):

```bash
make build-cli

# Исправление текста или потока stdin
./bin/ruspell fix --model model "ghbdtn, купитьтелефон и вообщем незнаю"

# Только починка раскладки (работает без загрузки модели)
echo "ghbdtn vbh" | ./bin/ruspell layout

# Структурированная диагностика в JSON
./bin/ruspell check --json --model model "лампа 60 ват и ктото"

# Параллельная потоковая обработка TSV-колонки с сохранением строгого порядка строк
./bin/ruspell tsv --model model --col 1 --workers 4 < queries.tsv > fixed.tsv

# Сводка по модели и версиям контрактов
./bin/ruspell info --model model
```

Если нужна только починка раскладки `EN↔RU` и защитные правила без словаря опечаток, достаточно `ruspell.New().FixLayout(text)` — движок работает сразу без файлов модели.

<a id="примеры-и-colab"></a>

### Примеры использования и Google Colab

Все локальные примеры запускаются без сети и проверяются в CI командой `make test-examples` (подробнее в [examples/README.md](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/examples/README.md)):

- [examples/01_layout_fixer](https://github.com/DimaKorshikov/ruspeller/tree/v0.5.7/examples/01_layout_fixer) — исправление раскладки EN→RU и RU→EN с сохранением знаков и защитой брендов.
- [examples/02_zero_harm_guardrails](https://github.com/DimaKorshikov/ruspeller/tree/v0.5.7/examples/02_zero_harm_guardrails) — защита от ложных правок (URL, артикулы, единицы, римские цифры, повторы, `WithWhitelist`/`WithOverrides`).
- [examples/03_typo_correction_basics](https://github.com/DimaKorshikov/ruspeller/tree/v0.5.7/examples/03_typo_correction_basics) — SymSpell на байтовых аренах, веса ЙЦУКЕН и JSON-вывод `Check()`.
- [examples/04_load_model](https://github.com/DimaKorshikov/ruspeller/tree/v0.5.7/examples/04_load_model) — загрузка версионированной модели `ruspell.Load("model")` с проверкой SHA-256 и белым списком.
- [examples/05_cli_and_segmentation](https://github.com/DimaKorshikov/ruspeller/tree/v0.5.7/examples/05_cli_and_segmentation) — биграммный контекст, разделение `1→2`, склейки `2→1`/`3→1`, дефисы и контраст профилей `ProfileSafe` vs `ProfileBalanced`.
- [examples/06_python_quickstart](https://github.com/DimaKorshikov/ruspeller/tree/v0.5.7/examples/06_python_quickstart) — Python-клиент `RuSpell` (`ctypes`, 0 зависимостей), проверка версии/ABI и кросс-языковые координаты Python / UTF-8 / UTF-16.
- [examples/07_python_batch_and_whitelist](https://github.com/DimaKorshikov/ruspeller/tree/v0.5.7/examples/07_python_batch_and_whitelist) — параллельный `fix_batch`, потоковый `fix_tsv` и словари `with_whitelist`/`with_overrides` без копирования памяти.
- **Интерактивные тетрадки Colab:**
  - [01_spellcheck_and_benchmarks.ipynb](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/examples/notebooks/01_spellcheck_and_benchmarks.ipynb) ([открыть в Google Colab](https://colab.research.google.com/github/DimaKorshikov/ruspeller/blob/v0.5.7/examples/notebooks/01_spellcheck_and_benchmarks.ipynb)) — состав 4-слойной модели, разбор вклада биграмм и склеек, сравнение с конкурентами и запуск Go-примеров.
  - [02_python_bindings_and_batch.ipynb](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/examples/notebooks/02_python_bindings_and_batch.ipynb) ([открыть в Google Colab](https://colab.research.google.com/github/DimaKorshikov/ruspeller/blob/v0.5.7/examples/notebooks/02_python_bindings_and_batch.ipynb)) — нативный Python-пакет, координаты правок, свои словари брендов, `fix_batch` и `fix_tsv`.

<details>
<summary>Структура репозитория</summary>

```text
ruspeller/
├── LICENSE                # MIT License для исходного кода
├── THIRD_PARTY_LICENSES   # Полная лицензионная атрибуция модели (CC BY-SA 3.0 + Unicode-3.0)
├── pyproject.toml         # Упаковка Python-пакета ruspell (0 зависимостей, PEP 639 лицензии)
├── setup.py               # Сборка libruspell (.so/.dylib/.dll) и 1 копии model/ в wheel
├── MANIFEST.in            # Состав sdist для сборки с компилятором Go
├── version.go             # Version (0.5.7), ABIVersion (1), ModelSchemaVersion (1)
├── doc.go                 # GoDoc-документация пакета ruspell для pkg.go.dev
├── options.go             # Options, ProfileSafe/Balanced, Result, Correction (+UTF16), Manifest
├── memfs.go               # Потокобезопасная in-memory fs.FS (LoadMemory / LoadTable)
├── tokenizer.go           # Lossless UTF-8 токенизатор (URL, email, теги, ударения, ЙЦУКЕН)
├── guard.go               # Защитный слой (артикулы, числа+единицы, римские, регистр, Mark)
├── layout.go              # Детектор раскладки EN→RU и RU→EN с границами фраз и брендами
├── error_model.go         # Веса ошибок ЙЦУКЕН, русская фонетика, удвоения, полногласие, перестановки
├── arena.go               # Плоские арены без GC, Bloom, 48-битный validSet и лимиты загрузки
├── symspell.go            # Префиксный SymSpell (D<=2), Noisy Channel, повторы 3+, орфографические удвоения
├── lm_bigram.go           # 48-битная биграммная таблица (5 байт/пара, 0 alloc), Stupid Backoff
├── segment.go             # Разделение 1→2, дефисы по словарю, склейка 2→1 и 3→1
├── ruspell.go             # Engine, снимки (model, manifest), LoadFS/LoadTable, FixBatch, Fingerprint
├── capi/                  # Стабильный C-ABI (ABI=1): libruspell.h, capi.go
├── python/ruspell/        # Python-пакет (ctypes, 0 deps, _LOADED_PID fork guard, framed batch)
├── packaging/conda-forge/ # Рецепт rattler-build v1 для conda-forge (5 платформ)
├── cmd/ruspell/           # Потоковый CLI: fix, layout, check --json, tsv --workers N, info, version
├── cmd/ruspell-wasm/      # Профили WebAssembly: ruspell-thin.wasm и ruspell-core.wasm
├── model/                 # Модель 2026.12.13 (unigrams, valid_words.fc.gz, bigrams.tsv.gz, manifest, LICENSE)
├── assets/                # Акварельная обложка cover.jpg и Light/Dark SVG-графики README
├── examples/              # 7 проверяемых примеров (5 Go + 2 Python) и 2 Colab-тетрадки notebooks/
├── benchmarks/            # eval_ruspell, compare_models.py (v2.0), render_charts.py, RESULTS.md
├── tools/                 # build_model.py, update_manifest.py и release_check.py
└── tests/                 # tests/golden/, capi_consumer_test.c, test_python_api.py, test_wasm.py, test_packaging.py, test_examples.py
```

</details>

<details>
<summary>Проверка репозитория и воспроизведение замеров локально</summary>

<br />

```bash
git clone https://github.com/DimaKorshikov/ruspeller.git
cd ruspeller

# Полный набор проверок (версии/ABI, SHA-256 модели, go vet, go test -race, C-ABI gcc, Python fork/spawn, WASM, примеры и тетрадки)
make release-check-strict
make test

# Сборка потокового CLI, разделяемой библиотеки, WASM-профилей и Light/Dark SVG-графиков
make build-cli
make build-lib
make build-wasm
make charts
```

</details>

---

## Границы проекта и документация

`ruspell` придерживается принципа «не делать монстра» внутри открытой экосистемы [rulemma.ru](https://rulemma.ru/) ([онлайн-инструменты](https://rulemma.ru/tools/), [единый HTTP API](https://rulemma.ru/api/), [документация](https://rulemma.ru/docs/)):
- **Внутри `ruspell`:** защита правильных слов, раскладка EN↔RU, опечатки (SymSpell + ЙЦУКЕН/фонетика + контекстные биграммы), склейки и разрывы слов, потоковый CLI, единый C-ABI (`ABI=1`), Python `ctypes` (`0` зависимостей) и WebAssembly (`thin`/`core`).
- **Вне `ruspell`:** морфология и склонение ([rulemma](https://github.com/DimaKorshikov/rulemma)), индексный фонетический поиск брендов ([rufuzzy](https://github.com/DimaKorshikov/rufuzzy)), нейросетевые трансформеры и стилистическая редактура.

Документация и исследования:
- [ROADMAP.md](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/ROADMAP.md) — этапы `v0.1.0` → `v1.0.0`, версионирование, публикация на PyPI / `conda-forge`, многоязычные обёртки и целевые критерии качества.
- [benchmarks/RESULTS.md](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/benchmarks/RESULTS.md) — полная таблица бенчмарков, пошаговый вклад слоёв, отпечатки датасетов и сырые счётчики.
- [docs/research/2026-11-29-landscape-and-architecture.md](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/docs/research/2026-11-29-landscape-and-architecture.md) — разбор рынка, архитектуры `JamSpell`, Яндекс.Спеллера и выбора Go.
- [docs/research/2026-11-29-cross-language-competitors-and-bindings.md](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/docs/research/2026-11-29-cross-language-competitors-and-bindings.md) — карта конкурентов по 8 языкам и стратегия тонких биндингов.
- [CONTRIBUTING.md](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/CONTRIBUTING.md) — как добавить регрессионный тест или сообщить о ложной правке.
- [CHANGELOG.md](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/CHANGELOG.md) — история версий.

## Авторы, лицензия и происхождение модели

Авторы: **Коршиков Дмитрий и Gemini**. Официальный сайт экосистемы: [rulemma.ru](https://rulemma.ru/).

- **Исходный код `ruspell`:** лицензия **MIT** — см. [LICENSE](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/LICENSE). При использовании движка без комплектной модели (`ruspell.New()`) или с собственными словарями (`LoadFS`/`LoadMemory`/`LoadTable`) действует только лицензия MIT.
- **Комплектные файлы модели (`model/unigrams.tsv.gz`, `model/valid_words.fc.gz`, `model/bigrams.tsv.gz`):** распространяются под лицензией **Creative Commons Attribution-ShareAlike 3.0 Unported ([CC BY-SA 3.0](https://creativecommons.org/licenses/by-sa/3.0/))** с полным перечнем источников, версий и преобразований в [THIRD_PARTY_LICENSES](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/THIRD_PARTY_LICENSES), [model/LICENSE](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/model/LICENSE) и [model/manifest.json](https://github.com/DimaKorshikov/ruspeller/blob/v0.5.7/model/manifest.json):
  - канонические обычные и дефисные русские словоформы [OpenCorpora](https://opencorpora.org/) через `pymorphy3-dicts-ru` `2.4.417150.4580142` (`CC-BY-SA-3.0`, теги `Erro`/`Dist`/`Abbr` исключены из униграмм; проверенные склоняемые `NOUN,Abbr` добавлены строго в защитный слой `valid_words.fc.gz`);
  - слой современной русской лексики 2018–2026 из [rulemma](https://github.com/DimaKorshikov/rulemma) (`MIT`);
  - единицы СИ/IT по [Unicode CLDR 49](https://cldr.unicode.org/) (`Unicode-3.0`, [unicode.org/license.txt](https://www.unicode.org/license.txt));
  - 64-уровневые логарифмически квантованные частоты униграмм и биграмм из обезличенной агрегированной статистики письменной русской речи (без сырых текстов и без ASR-транскриптов).
