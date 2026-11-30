<div align="center">

<a href="https://rulemma.ru/">
  <img src="assets/cover.jpg" alt="ruspell — быстрый корректор русских опечаток и раскладки клавиатуры по принципу «не навреди»" width="900" />
</a>

<h1>ruspell</h1>

<p>Быстрый корректор русских опечаток и неверной раскладки клавиатуры по принципу «не навреди»<br />
Go (stdlib, 0 зависимостей) · трёхслойная квантованная модель (1.98 МБ)</p>

<p>
  <a href="https://github.com/DimaKorshikov/ruspeller/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/DimaKorshikov/ruspeller/ci.yml?style=flat-square&label=CI" alt="CI" /></a>
  <a href="https://pkg.go.dev/github.com/DimaKorshikov/ruspeller"><img src="https://img.shields.io/badge/pkg.go.dev-reference-4E7B99?style=flat-square" alt="Go Reference" /></a>
  <a href="https://rulemma.ru/"><img src="https://img.shields.io/badge/ecosystem-rulemma.ru-C46542?style=flat-square" alt="Ecosystem rulemma.ru" /></a>
  <a href="https://github.com/DimaKorshikov/ruspeller/releases/tag/v0.1.1"><img src="https://img.shields.io/badge/release-v0.1.1-4F7D63?style=flat-square" alt="Release v0.1.1" /></a>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.23%2B-4E7B99?style=flat-square" alt="Go 1.23+" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/Code-MIT-2E3538?style=flat-square" alt="Code License MIT" /></a>
  <a href="THIRD_PARTY_LICENSES"><img src="https://img.shields.io/badge/Model-CC%20BY--SA%203.0-6E7470?style=flat-square" alt="Model Data CC BY-SA 3.0" /></a>
</p>

<p>
  <a href="#архитектура-конвейера">Архитектура</a> ·
  <a href="#сравнение-с-конкурентами-и-бенчмарк">Бенчмарк</a> ·
  <a href="#быстрый-старт">Быстрый старт</a> ·
  <a href="#примеры-и-colab">Примеры и Colab</a> ·
  <a href="ROADMAP.md">Дорожная карта</a> ·
  <a href="CHANGELOG.md">Changelog</a>
</p>

<p><sub>39.6 МиБ RSS после загрузки · 124 202 слов/с (Go, 1 поток) · Broken Rate 0.20% (RUSpellRU) · 0/2 020 поломок FixLayout · 3.02M защитных форм за 1.98 МиБ</sub></p>

</div>

---

## Зачем появилась эта библиотека

Открытые корректоры русского языка обычно распадаются на две крайности. Классические словарные и n-gram решения (`Hunspell`, `SymSpell`, `pyspellchecker`, `JamSpell`) портят от 2% до 15% изначально правильных слов — особенно на брендах, сокращениях, артикулах и новой лексике, — а `JamSpell` к тому же не собирается на Python 3.12 из-за SWIG. Нейросетевые трансформеры (`AI Forever SAGE`) и облачные API (`Яндекс.Спеллер`) дают высокое качество, но требуют GPU и сотен мегабайт весов, либо упираются в сетевые задержки, суточные квоты и невозможность загрузить свой словарь брендов.

`ruspell` закрывает свободную нишу между ними: локальный корректор на чистом Go с нулём внешних зависимостей, построенный по принципу «не навреди» (приоритет точности над агрессивными правками). В поиске, каталогах и аналитике одна ложная замена правильного слова (`купить макита` → `купить макета`, `15000 руб` → `15000 рыб`, `приве́т` → `привел́т`) обходится дороже, чем пропуск редкой опечатки.

| Задача | Типичная ошибка без защиты слов | ruspell 0.1.1 |
|---|---|---|
| Раскладка EN→RU и знаки | не чинится или ломает пунктуацию | `gj;fkeqcnf` → пожалуйста, `ghbdtn vbh` → привет мир |
| Обратная раскладка RU→EN | не поддерживается | `руддщ цщкдв` → hello world, `знерщт` → python |
| Бренды, аббревиатуры, ударения | `KFC` → ЛАС, `руб` → рыб, `приве́т` → привел́т | не трогает бренды, `BBC`/`KFC`, `RTX-4070`, `руб`, знаки ударения и NFD |
| Живой русский 2018–2026 | искажает промпты, вайб, кэшбэк, видосы | защищены в 3-слойной модели вместе с 3.02M форм RU |
| Опечатки и повторы | пропускает длинные слова или удваивает ложные правки | `телеыон` → телефон, `аккамулятор` → аккумулятор, `каааак` → как |
| Ресурсы (1 поток Go) | 28–511 МиБ пик RSS, 27–43 190 слов/с в Python | 39.6 МиБ RSS (пик 73.5 МиБ), 124k слов/с (FixLayout 701k слов/с) |

---

<a id="архитектура-конвейера"></a>

## Архитектура конвейера

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/pipeline-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="assets/pipeline-light.svg" />
    <img src="assets/pipeline-light.svg" alt="Архитектура конвейера ruspell: защитный слой, раскладка EN↔RU, байтовая арена SymSpell и взвешенный выбор" width="960" />
  </picture>
</p>

Вместо одного смешанного словаря `ruspell` разделяет модель ([model/manifest.json](model/manifest.json)) на три независимых слоя общим объёмом 1.98 МБ на диске:

1. **Слой кандидатов и частот (`unigrams.tsv.gz`, 65 000 форм, 296 КБ)** — квантованные агрегированные частоты письменной русской речи (61 дискретный логарифмический уровень от 2 до 10 000 000), прошедшие верификацию через канонический словарь (без сырых текстов, без ASR-субтитров и без частых опечаток вроде `манитор` или `аккамулятор`). Индексируется префиксным SymSpell + Bloom-фильтром в плоской байтовой арене без GC-указателей.
2. **Слой защитных валидных форм (`valid_words.fc.gz`, 2 957 123 формы, 1.69 МиБ / 1.77 МБ)** — все чистые канонические формы OpenCorpora (без тегов `Erro`/`Dist`/`Abbr`), дополненные слоем живого русского 2018–2026, единицами СИ/IT и стандартными русскими сокращениями (`руб`, `тыс`, `млн`, `шт`, `гост`, `ндс`). В памяти хранится в 48-битной radix-таблице из двух плоских срезов (`~11.5 МБ` RAM, 0 GC-указателей, поиск ~20 нс).
3. **Манифест целостности (`manifest.json`, `schema_version = 1`)** — версия модели (`2026.11.2`), минимальная версия движка, точные счётчики, контрольные суммы SHA-256, сетка квантования и полная лицензионная атрибуция ([THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES), [model/LICENSE](model/LICENSE)). При загрузке `Load` / `LoadFS` / `LoadMemory` / `LoadTable` проверяются все контрольные суммы и бюджеты ресурсов (`ErrModelLimitExceeded`), а при ошибке догрузки активный неизменяемый снимок `(model, manifest)` остаётся нетронутым.

---

<a id="сравнение-с-конкурентами-и-бенчмарк"></a>

## Сравнение с конкурентами и бенчмарк

Сравнение выполнено воспроизводимым скриптом [benchmarks/compare_models.py](benchmarks/compare_models.py) в изолированных подпроцессах с единым пословным оценщиком `v2.0` на открытых ручных эталонах AI Forever SAGE (`RUSpellRU test`, 2 008 пар; `MultidomainGold test`, 4 107 пар, 7 доменов) и историческом срезе `RuSpellGold` (1 711 пар, 100% входит в `MultidomainGold`). Среда: Linux x86_64, AMD Ryzen 9 5950X, Go 1.23.4 (`GOMAXPROCS=1`), Python 3.12.3.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/benchmark-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="assets/benchmark-light.svg" />
    <img src="assets/benchmark-light.svg" alt="Бенчмарк ruspell против Hunspell, symspellpy, autocorrect и pyspellchecker: F1, Broken Rate, скорость и пик RSS" width="960" />
  </picture>
</p>

| Движок | RUSpellRU F1 | Multi F1 | Broken Rate* | Пик RSS | Скорость (слов/с) |
|---|---:|---:|---:|---:|---:|
| **ruspell 0.1.1 (Safe, Go)** | 46.4% | 41.9% | 0.20% / 0.42% | 73.5 МБ† | 124 202 |
| ruspell 0.1.1 (Balanced, Go) | 45.1% | 39.5% | 0.30% / 0.68% | 73.5 МБ† | 111 278 |
| Hunspell (spylls + LibreOffice ru_RU) | 31.1% | 27.3% | 2.15% / 3.92% | 140.8 МБ | 90 |
| symspellpy 6.10 (ru_50k) | 29.5% | 13.4% | 8.45% / 9.46% | 125.0 МБ | 43 190 |
| symspellpy 6.10 (униграммы ruspell) | 27.1% | 14.5% | 8.10% / 8.75% | 137.4 МБ | 29 090 |
| autocorrect 2.6.1 (ru) | 21.5% | 28.7% | 1.47% / 1.99% | 511.0 МБ | 380 |
| pyspellchecker 0.9.1 (ru) | 17.1% | — | 14.97% / — | 27.9 МБ | 27 |
| No-Op (оставить ввод) | 0.0% | 0.0% | 0.00% / 0.00% | 24.8 МБ | — |

<sub>*Broken Rate указан парой «RUSpellRU / MultidomainGold» — это доля изначально правильных исходных слов, которые движок испортил (`0..100%`, лишние вставки считаются отдельно).<br />†Установившийся RSS ruspell после загрузки модели — 39.6 МиБ (живой HeapAlloc 33.5 МиБ, 6 422 объекта). Пик RSS процесса измеряется по `VmHWM` за всё время работы подпроцесса (включая загрузку входного корпуса и построение индекса).<br />JamSpell (C++/SWIG): исторический статус среды — на Python 3.12 сборка падает на `SWIG AssertionError`; опубликованный ориентир из статьи SAGE — RUSpellRU F1 36.9%, MultidomainGold F1 28.0%.</sub>

**Раздельный контроль раскладки (`FixLayout`) и чистых текстов для полного `Fix`:**
- регрессионный набор `tests/golden/golden_layout.tsv`: `EN→RU` 22/22 (100.0%), консервативный `RU→EN` 4/4 (100.0%);
- независимый отложенный срез раскладки (не пересекается с `golden_layout.tsv`): `EN→RU` 51/60 (85.0%), консервативный `RU→EN` 1/20 (5.0% — из-за строгой защиты от ложного перевода редких латинских терминов);
- **только `FixLayout`** на 2 020 чистых предложениях и запросах с брендами (43 482 пробельных слова): изменено 0 строк (0.000%, односторонняя 95%-я верхняя граница Clopper-Pearson 0.148%), скорость 701 255 слов/с;
- **полный `Fix` (`Safe`)** на тех же 2 020 чистых строках (42 965 токенов оценщика): изменены 184 строки (9.11%), пословная доля изменённых чистых слов — 200/42 965 (0.465%).

Полные матрицы с Precision/Recall (`RUSpellRU` Precision `Safe` 69.4%, `MultidomainGold` 57.7%), очищенный от пересечения с `train` срез `RUSpellRU` (2 004 уникальные пары), срез `RuSpellGold` (43.3% F1), контрольные суммы SHA-256 входных наборов данных, сырые числители и внешние ориентиры (`Яндекс.Спеллер`, `SAGE FredT5`, `GPT-4`) лежат в [benchmarks/RESULTS.md](benchmarks/RESULTS.md) и [benchmarks/results.json](benchmarks/results.json).

### Открытые оговорки по методике замера

1. **Протокол оценки (`v2.0`).** Для всех локальных участников используется единый пословный оценщик (без штрафа за пунктуацию, регистр и `ё→е`, с независимой оценкой соседних 1-к-1 замен и раздельным учётом испорченных правильных слов `broken_clean` и лишних вставок `extra_insertions`). Эти числа нельзя напрямую смешивать с опубликованными таблицами `ERRANT Spell` из статьи EACL 2024 для нейросетей (`SAGE FredT5`, `GPT-4`).
2. **Пересечения наборов.** Все 1 711 пар `RuSpellGold` (100.0%) входят в `MultidomainGold` (4 107 пар), поэтому `RuSpellGold` вынесен отдельно и не усредняется с `MultidomainGold`. В исходном `RUSpellRU` одна тестовая пара совпадает с `train` и три дублируются — очищенный срез (2 004 пары) публикуется рядом с полным в [benchmarks/RESULTS.md](benchmarks/RESULTS.md).
3. **Униграммный этап `v0.1.x` и склейки.** В ветке `0.1` движок ещё не разделяет слитные фразы (`вообщем` → `в общем`, `ктото` → `кто-то`, `купитьтелефон` → `купить телефон`) и не меняет уже валидные слова по контексту (`не`/`ни`). Попытки исправить слитные несловарные токены одним словом ограничивают `RUSpellRU` Precision в `Safe` уровнем 69.4% (при порче чистых слов 0.20%). Биграммный контекст и сегментация склеек запланированы в `v0.2.0`.
4. **Калибровка.** Веса ошибок и пороги `maxCost(qLen)` подбирались на обучающей части `RUSpellRU train` (2 000 пар); тестовые наборы `RUSpellRU test` и `MultidomainGold test` использовались только для оценки.
5. **Скорость медленных pure-Python конкурентов.** Для `spylls`, `pyspellchecker` и `autocorrect` холодный старт, RSS и скорость (`слов/с`) измерены строго в одном потоке на первых 250 предложениях (для `autocorrect` скорость и качество замерены через один и тот же пословный вызов `autocorrect_word`). Для итогового качества на 6 115 предложениях пословная таблица вычислялась параллельно (`pyspellchecker` ограничен набором `RUSpellRU` из-за скорости 27 слов/с). Замеры времени выполнены на рабочей машине под фоновой нагрузкой, поэтому абсолютные `слов/с` зависят от железа и загрузки CPU.

### Когда лучше взять SAGE или Яндекс.Спеллер

- Берите [ai-forever/sage](https://github.com/ai-forever/sage) (`fredt5-distilled-95m`), если нужен контекстный разбор омофонов, согласование падежей и пунктуация в длинных текстах, а в инфраструктуре есть GPU или бюджет на нейросети.
- Берите Яндекс.Спеллер, если нужен готовый облачный API без собственной инфраструктуры и вы укладываетесь в суточные квоты (10k запросов / 10M символов) и условия лицензии.
- Берите **ruspell**, если нужен локальный движок без сети и GPU со скоростью сотни тысяч слов в секунду, предсказуемой памятью около 40 МБ, защитой своих брендов и починкой раскладки.

---

<a id="быстрый-старт"></a>

## Быстрый старт

Модуль `github.com/DimaKorshikov/ruspeller` не имеет внешних runtime-зависимостей (Go 1.23+ `stdlib`).

```bash
go get github.com/DimaKorshikov/ruspeller@v0.1.1
```

```go
package main

import (
	"fmt"
	"log"

	"github.com/DimaKorshikov/ruspeller"
)

func main() {
	// Загрузка версионированной 3-слойной модели (проверяет manifest.json, SHA-256 и лимиты)
	base, err := ruspell.Load("model")
	if err != nil {
		log.Fatalf("load model: %v", err)
	}

	// Подключение доменного белого списка брендов и точечных замен без копирования арен
	eng := base.
		WithWhitelist("макита", "сяоми").
		WithOverrides(map[string]string{"ушм": "болгарка"})

	fmt.Println(eng.Fix("ghbdtn, хочу купить телеыон и кросовки!"))
	// привет, хочу купить телефон и кроссовки!

	fmt.Println(eng.Fix("Нужен аккамулятор и манитор для RTX-4070"))
	// Нужен аккумулятор и монитор для RTX-4070

	fmt.Println(eng.Fix("купить макита и ушм по цене 15000 руб"))
	// купить макита и болгарка по цене 15000 руб

	// Структурированная проверка с координатами и кандидатами
	res := eng.Check("Првиет, синхрафазатрон!")
	for _, c := range res.Corrections {
		fmt.Printf("%s -> %s (kind=%s, row=%d, col=%d, conf=%.2f)\n",
			c.Word, c.Corrected, c.Kind, c.Row, c.Col, c.Confidence)
	}
}
```

Если нужна только починка раскладки `EN↔RU` и защитные правила без словаря опечаток, достаточно `ruspell.New().FixLayout(text)` — движок работает сразу без загрузки файлов с диска.

<a id="примеры-и-colab"></a>

### Примеры использования и Google Colab

Все локальные примеры запускаются без сети и проверяются в CI командой `make test-examples` (подробнее в [examples/README.md](examples/README.md)):

- [examples/01_layout_fixer](examples/01_layout_fixer/) — исправление раскладки EN→RU и RU→EN с сохранением знаков и защитой брендов.
- [examples/02_zero_harm_guardrails](examples/02_zero_harm_guardrails/) — защита от ложных правок (URL, артикулы, единицы, римские цифры, повторы, `WithWhitelist`/`WithOverrides`).
- [examples/03_typo_correction_basics](examples/03_typo_correction_basics/) — SymSpell на байтовых аренах, ЙЦУКЕН/фонетические веса и JSON-вывод `Check()`.
- [examples/04_load_model](examples/04_load_model/) — загрузка трёхслойной модели `ruspell.Load("model")` с проверкой SHA-256 и доменным белым списком.
- **Интерактивная тетрадка Colab:** [01_spellcheck_and_benchmarks.ipynb](examples/notebooks/01_spellcheck_and_benchmarks.ipynb) ([открыть в Google Colab](https://colab.research.google.com/github/DimaKorshikov/ruspeller/blob/v0.1.1/examples/notebooks/01_spellcheck_and_benchmarks.ipynb)) — состав трёхслойной модели, контрольные наборы и сравнение с конкурентами.

<details>
<summary>Структура репозитория</summary>

```text
ruspeller/
├── LICENSE                # MIT License для исходного кода
├── THIRD_PARTY_LICENSES   # Полная лицензионная атрибуция модели (CC BY-SA 3.0 + Unicode-3.0)
├── version.go             # Version (0.1.1), ABIVersion (1), ModelSchemaVersion (1)
├── doc.go                 # GoDoc-документация пакета ruspell для pkg.go.dev
├── options.go             # Options, ProfileSafe/Balanced, Result, Correction, Manifest
├── memfs.go               # Потокобезопасная in-memory fs.FS (LoadMemory / LoadTable)
├── tokenizer.go           # Lossless UTF-8 токенизатор (URL, email, теги, ударения, ЙЦУКЕН)
├── guard.go               # Защитный слой (артикулы, числа+единицы, римские, регистр, Mark)
├── layout.go              # Детектор раскладки EN→RU и RU→EN с границами фраз и брендами
├── error_model.go         # Веса ошибок ЙЦУКЕН, русская фонетика, удвоения, ь/ъ
├── arena.go               # Плоские арены без GC, Bloom, 48-битный validSet и лимиты загрузки
├── symspell.go            # Префиксный SymSpell (D<=2), Noisy Channel, повторы 3+
├── ruspell.go             # Engine, атомарные снимки (model, manifest), LoadFS/LoadTable, FixBatch
├── model/                 # Модель 2026.11.2 (unigrams, valid_words.fc.gz, manifest, LICENSE)
├── assets/                # Акварельная обложка cover.jpg и Light/Dark SVG-графики README
├── examples/              # 4 проверяемых Go-примера (01..04) и Colab-тетрадка notebooks/
├── benchmarks/            # eval_ruspell, compare_models.py (v2.0), render_charts.py, RESULTS.md
├── tools/                 # build_model.py, update_manifest.py и release_check.py
└── tests/                 # tests/golden/, test_examples.py и test_evaluator.py
```

</details>

<details>
<summary>Проверка репозитория и воспроизведение замеров локально</summary>

<br />

```bash
git clone https://github.com/DimaKorshikov/ruspeller.git
cd ruspeller

# Полный набор проверок (версии, SHA-256 и квантование модели, go vet, go test -race, примеры и тетрадки)
make release-check-strict
make test

# Перегенерация Light/Dark SVG-графиков из benchmarks/results.json
make charts
```

</details>

---

## Границы проекта и документация

`ruspell` придерживается принципа «не делать монстра» внутри экосистемы [rulemma](https://github.com/DimaKorshikov/rulemma):
- **Внутри `ruspell`:** защита правильных слов, раскладка EN↔RU, опечатки (SymSpell + ЙЦУКЕН/фонетика + биграммы в `v0.2`), склейки/разрывы (`v0.2`), единый C-ABI (`v0.3`), Python/TS/PHP/.NET/JVM обёртки и WASM.
- **Вне `ruspell`:** морфология и склонение ([rulemma](https://github.com/DimaKorshikov/rulemma)), индексный фонетический матчинг справочников брендов ([rufuzzy](https://github.com/DimaKorshikov/rufuzzy)), нейросетевые трансформеры и стилистическая редактура.

Документация и исследования:
- [ROADMAP.md](ROADMAP.md) — этапы `v0.1.0` → `v1.0.0`, версионирование, публикация на PyPI / `conda-forge`, многоязычные обёртки и целевые критерии качества.
- [benchmarks/RESULTS.md](benchmarks/RESULTS.md) — полная таблица бенчмарков, отпечатки датасетов и сырые счётчики.
- [docs/research/2026-11-29-landscape-and-architecture.md](docs/research/2026-11-29-landscape-and-architecture.md) — разбор рынка, архитектуры `JamSpell`, Яндекс.Спеллера и выбора Go.
- [docs/research/2026-11-29-cross-language-competitors-and-bindings.md](docs/research/2026-11-29-cross-language-competitors-and-bindings.md) — карта конкурентов по 8 языкам и стратегия тонких биндингов.
- [CONTRIBUTING.md](CONTRIBUTING.md) — как добавить регрессионный тест или сообщить о ложной правке.
- [CHANGELOG.md](CHANGELOG.md) — история версий.

## Авторы, лицензия и происхождение модели

Авторы: **Коршиков Дмитрий и Gemini**. Официальный сайт экосистемы: [rulemma.ru](https://rulemma.ru/).

- **Исходный код `ruspell`:** лицензия **MIT** — см. [LICENSE](LICENSE). При использовании движка без комплектной модели (`ruspell.New()`) или с собственными словарями (`LoadFS`/`LoadMemory`/`LoadTable`) действует только лицензия MIT.
- **Комплектные файлы модели (`model/unigrams.tsv.gz`, `model/valid_words.fc.gz`):** распространяются под лицензией **Creative Commons Attribution-ShareAlike 3.0 Unported ([CC BY-SA 3.0](https://creativecommons.org/licenses/by-sa/3.0/))** с полным перечнем источников, версий и преобразований в [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES), [model/LICENSE](model/LICENSE) и [model/manifest.json](model/manifest.json):
  - канонические русские словоформы [OpenCorpora](https://opencorpora.org/) через `pymorphy3-dicts-ru` `2.4.417150.4580142` (`CC-BY-SA-3.0`, исключены теги `Erro`/`Dist`/`Abbr`);
  - слой современной русской лексики 2018–2026 из [rulemma](https://github.com/DimaKorshikov/rulemma) (`MIT`);
  - единицы СИ/IT по [Unicode CLDR 49](https://cldr.unicode.org/) (`Unicode-3.0`, [unicode.org/license.txt](https://www.unicode.org/license.txt));
  - 64-уровневые логарифмически квантованные частоты из обезличенной агрегированной статистики письменной русской речи (без сырых текстов и без ASR-транскриптов).
