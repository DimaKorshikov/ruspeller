<div align="center">

<a href="https://rulemma.ru/">
  <img src="assets/cover.jpg" alt="ruspell — быстрый Zero-Harm корректор русских опечаток и раскладки клавиатуры" width="900" />
</a>

<h1>ruspell</h1>

<p>Быстрый корректор русских опечаток и неверной раскладки клавиатуры по принципу «не навреди»<br />
Go (stdlib, 0 зависимостей) · трёхслойная открытая модель (2.06 МБ)</p>

<p>
  <a href="https://github.com/DimaKorshikov/ruspeller/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/DimaKorshikov/ruspeller/ci.yml?style=flat-square&label=CI" alt="CI" /></a>
  <a href="https://pkg.go.dev/github.com/DimaKorshikov/ruspeller"><img src="https://img.shields.io/badge/pkg.go.dev-reference-4E7B99?style=flat-square" alt="Go Reference" /></a>
  <a href="https://rulemma.ru/"><img src="https://img.shields.io/badge/ecosystem-rulemma.ru-C46542?style=flat-square" alt="Ecosystem rulemma.ru" /></a>
  <a href="https://github.com/DimaKorshikov/ruspeller/releases/tag/v0.1.0"><img src="https://img.shields.io/badge/release-v0.1.0-4F7D63?style=flat-square" alt="Release v0.1.0" /></a>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.23%2B-4E7B99?style=flat-square" alt="Go 1.23+" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-2E3538?style=flat-square" alt="License MIT" /></a>
</p>

<p>
  <a href="#архитектура-конвейера">Архитектура</a> ·
  <a href="#сравнение-с-конкурентами-и-бенчмарк">Бенчмарк</a> ·
  <a href="#быстрый-старт">Быстрый старт</a> ·
  <a href="#примеры-и-colab">Примеры и Colab</a> ·
  <a href="ROADMAP.md">Дорожная карта</a> ·
  <a href="CHANGELOG.md">Changelog</a>
</p>

<p><sub>40.4 МБ RSS после загрузки · 443 066 слов/с (Go, 1 поток) · Broken Rate 0.21% (RUSpellRU) · 0/2 020 поломок раскладки · 3.02M защитных форм за 2.06 МБ</sub></p>

</div>

---

## Зачем появилась эта библиотека

Открытые корректоры русского языка обычно распадаются на две крайности. Классические словарные и n-gram решения (`Hunspell`, `SymSpell`, `pyspellchecker`, `JamSpell`) портят от 2% до 15% изначально правильных слов — особенно на брендах, сокращениях, артикулах и новой лексике, — а `JamSpell` к тому же не собирается на Python 3.12 из-за SWIG. Нейросетевые трансформеры (`AI Forever SAGE`) и облачные API (`Яндекс.Спеллер`) дают высокое качество, но требуют GPU и сотен мегабайт весов, либо упираются в сетевые задержки, суточные квоты и невозможность загрузить свой словарь брендов.

`ruspell` закрывает свободную нишу между ними: локальный корректор на чистом Go с нулём внешних зависимостей, построенный по принципу «не навреди» (приоритет точности над агрессивными правками). В поиске, каталогах и аналитике одна ложная замена правильного слова (`купить макита` → `купить макета`, `15000 руб` → `15000 рыб`) обходится дороже, чем пропуск редкой опечатки.

| Задача | Типичная ошибка без защиты слов | ruspell 0.1.0 |
|---|---|---|
| Раскладка EN→RU и знаки | не чинится или ломает пунктуацию | `gj;fkeqcnf` → пожалуйста, `ghbdtn vbh` → привет мир |
| Обратная раскладка RU→EN | не поддерживается | `руддщ цщкдв` → hello world, `знерщт` → python |
| Бренды, аббревиатуры, единицы | `KFC` → ЛАС, `руб` → рыб, `Nettrader.` → туеекфвукю | не трогает бренды, `BBC`/`KFC`, `RTX-4070`, `256гб`, `руб` |
| Живой русский 2018–2026 | искажает промпты, вайб, кэшбэк, видосы | защищены в 3-слойной модели вместе с 3.02M форм RU |
| Опечатки и повторы | пропускает длинные слова или удваивает ложные правки | `телеыон` → телефон, `аккамулятор` → аккумулятор, `каааак` → как |
| Ресурсы (1 поток Go) | 120–510 МБ RSS, 37–780 слов/с в Python | 40.4 МБ RSS (пик 72.9 МБ), 443k слов/с |

---

<a id="архитектура-конвейера"></a>

## Архитектура конвейера

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/pipeline-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="assets/pipeline-light.svg" />
    <img src="assets/pipeline-light.svg" alt="Архитектура конвейера ruspell: Zero-Harm защита, раскладка EN↔RU, байтовая арена SymSpell и Noisy Channel" width="960" />
  </picture>
</p>

Вместо одного смешанного словаря `ruspell` разделяет модель ([model/manifest.json](model/manifest.json)) на три независимых слоя общим объёмом 2.06 МБ на диске:

1. **Слой кандидатов и частот (`unigrams.tsv.gz`, 65 000 форм, 381 КБ)** — агрегированные частоты письменной русской речи с консервативным разговорным полом, прошедшие верификацию через канонический словарь (без сырых текстов, ASR-субтитров и частых опечаток вроде `манитор` или `аккамулятор`). Индексируется префиксным SymSpell + Bloom-фильтром в плоской байтовой арене без GC-указателей.
2. **Слой защитных валидных форм (`valid_words.fc.gz`, 2 957 123 формы, 1.72 МБ)** — все чистые канонические формы OpenCorpora (без тегов `Erro`/`Dist`/`Abbr`), дополненные слоем живого русского 2018–2026, единицами СИ/IT и стандартными русскими сокращениями (`руб`, `тыс`, `млн`, `шт`, `гост`, `ндс`). В памяти хранится в 48-битной radix-таблице из двух плоских срезов (`~11.5 МБ` RAM, 0 GC-указателей, поиск ~20 нс).
3. **Манифест целостности (`manifest.json`, `schema_version = 1`)** — версия модели (`2026.11.1`), минимальная версия движка, точные счётчики, контрольные суммы SHA-256 и происхождение данных. При загрузке `Load` / `LoadFS` / `LoadMemory` / `LoadTable` проверяются все контрольные суммы, а при ошибке догрузки сохраняется предыдущий рабочий снимок.

---

<a id="сравнение-с-конкурентами-и-бенчмарк"></a>

## Сравнение с конкурентами и бенчмарк

Сравнение выполнено одним воспроизводимым скриптом [benchmarks/compare_models.py](benchmarks/compare_models.py) в изолированных подпроцессах с единым пословным оценщиком на открытых ручных эталонах AI Forever SAGE (`RUSpellRU test`, 2 008 пар; `MultidomainGold test`, 4 107 пар, 7 доменов) и историческом срезе `RuSpellGold` (1 711 пар, 100% входит в `MultidomainGold`). Среда: Linux x86_64, AMD Ryzen 9 5950X, Go 1.23.4 (`GOMAXPROCS=1`), Python 3.12.3.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/benchmark-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="assets/benchmark-light.svg" />
    <img src="assets/benchmark-light.svg" alt="Бенчмарк ruspell против Hunspell, symspellpy, autocorrect и pyspellchecker: F1, Broken Rate, скорость и пик RSS" width="960" />
  </picture>
</p>

| Движок | RUSpellRU F1 | Multi F1 | Broken Rate* | Пик RSS | Скорость (слов/с) |
|---|---:|---:|---:|---:|---:|
| **ruspell 0.1.0 (Safe, Go)** | 44.0% | 42.2% | 0.21% / 0.43% | 72.9 МБ† | 443 066 |
| ruspell 0.1.0 (Balanced, Go) | 43.2% | 39.5% | 0.31% / 0.69% | 72.8 МБ† | 404 054 |
| Hunspell (spylls + LibreOffice ru_RU) | 29.5% | 26.3% | 2.15% / 3.92% | 137.8 МБ | 143 |
| symspellpy 6.10 (ru_50k) | 24.2% | 11.8% | 8.45% / 9.46% | 120.7 МБ | 65 113 |
| symspellpy 6.10 (униграммы ruspell) | 23.2% | 13.2% | 7.99% / 8.52% | 133.1 МБ | 79 348 |
| autocorrect 2.6.1 (ru) | 19.1% | 27.8% | 1.47% / 1.99% | 510.7 МБ | 780 |
| pyspellchecker 0.9.1 (ru) | 12.9% | — | 14.97% / — | 23.7 МБ | 37 |
| No-Op (оставить ввод) | 0.0% | 0.0% | 0.00% / 0.00% | 20.4 МБ | — |

<sub>*Broken Rate указан парой «RUSpellRU / MultidomainGold» — это доля изначально правильных слов, которые движок испортил.<br />†Установившийся RSS ruspell после загрузки модели — 40.4 МБ (живой HeapAlloc 33.5 МБ, 6 423 объекта). Пик 72.9 МБ возникает один раз во время построения SymSpell-индекса.<br />JamSpell (C++/SWIG) не собирается на Python 3.12 (`SWIG AssertionError`); его опубликованный ориентир из статьи SAGE — RUSpellRU F1 36.9%, MultidomainGold F1 28.0%.</sub>

**Контроль раскладки и защита чистых текстов (`FixLayout`):**
- контрольный набор `EN→RU`: 22/22 (100.0%), консервативный `RU→EN`: 4/4 (100.0%);
- независимая чистая выборка из 2 020 предложений и смешанных запросов с брендами (43 482 слов): испорчено 0 строк (0.000%), односторонняя 95%-я верхняя граница Clopper-Pearson составляет 0.148%;
- скорость `FixLayout` в одном потоке Go: 946 619 слов/с.

Полные матрицы с Precision/Recall, срезом `RuSpellGold` (42.7% F1 у `ruspell Safe`), сырыми числителями `TP / Wrong fix / FN / Broken` и внешними ориентирами (`Яндекс.Спеллер`, `SAGE FredT5`, `GPT-4`) лежат в [benchmarks/RESULTS.md](benchmarks/RESULTS.md) и [benchmarks/results.json](benchmarks/results.json).

### Открытые оговорки по методике замера

1. **Протокол оценки.** Для всех локальных участников используется единый пословный оценщик без штрафа за пунктуацию, регистр и `ё→е`. Это честно уравнивает библиотеки между собой, но такие числа нельзя напрямую смешивать с опубликованными таблицами `ERRANT Spell` из статьи EACL 2024 для нейросетей (`SAGE FredT5`, `GPT-4`).
2. **Пересечение `RuSpellGold` и `MultidomainGold`.** Все 1 711 пар `RuSpellGold` (100.0%) входят в `MultidomainGold` (4 107 пар), поэтому в отчёте `RuSpellGold` вынесен отдельно как исторический 5-доменный срез и никогда не усредняется с `MultidomainGold`.
3. **Униграммный этап `v0.1` и склейки.** В версии `0.1.0` движок ещё не разделяет слитные фразы (`вообщем` → `в общем`, `ктото` → `кто-то`, `незнаю` → `не знаю`) и не меняет уже валидные слова по контексту (`не`/`ни`). Именно на таких склейках `RUSpellRU` Precision в `Safe` равен 64.7% (при доле порчи чистых слов 0.21%). Биграммный контекст и разделение слитных слов запланированы в `v0.2.0`.
4. **Калибровка без утечки в тест.** Все веса ошибок и пороги `maxCost(qLen)` настраивались строго на обучающей части `RUSpellRU train` (2 000 пар); тестовые наборы `RUSpellRU test` и `MultidomainGold test` использовались только для независимой оценки.
5. **Скорость медленных pure-Python конкурентов.** Для `spylls`, `pyspellchecker` и `autocorrect` холодный старт, RSS и скорость (`слов/с`) измерены строго в одном потоке на срезе из 250 предложений. Чтобы рассчитать итоговое качество на всех 6 115 предложениях без таймаутов, детерминированная пословная таблица вычислялась параллельно (`pyspellchecker` ограничен набором `RUSpellRU` из-за скорости 37 слов/с).

### Когда лучше взять SAGE или Яндекс.Спеллер

- Берите [ai-forever/sage](https://github.com/ai-forever/sage) (`fredt5-distilled-95m`), если нужен контекстный разбор омофонов, согласование падежей и пунктуация в длинных текстах, а в инфраструктуре есть GPU или бюджет на нейросети.
- Берите Яндекс.Спеллер, если нужен готовый облачный API без собственной инфраструктуры и вы укладываетесь в суточные квоты (10k запросов / 10M символов) и условия лицензии.
- Берите **ruspell**, если нужен локальный движок без сети и GPU со скоростью сотни тысяч слов в секунду, предсказуемой памятью около 40 МБ, защитой своих брендов и починкой раскладки.

---

<a id="быстрый-старт"></a>

## Быстрый старт

Модуль `github.com/DimaKorshikov/ruspeller` не имеет внешних runtime-зависимостей (Go 1.23+ `stdlib`).

```bash
go get github.com/DimaKorshikov/ruspeller@v0.1.0
```

```go
package main

import (
	"fmt"
	"log"

	"github.com/DimaKorshikov/ruspeller"
)

func main() {
	// Загрузка версионированной 3-слойной модели (проверяет manifest.json и SHA-256)
	base, err := ruspell.Load("model")
	if err != nil {
		log.Fatalf("load model: %v", err)
	}

	// Zero-copy overlay для доменного белого списка брендов и точечных замен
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
- **Интерактивная тетрадка Colab:** [01_spellcheck_and_benchmarks.ipynb](examples/notebooks/01_spellcheck_and_benchmarks.ipynb) ([открыть в Google Colab](https://colab.research.google.com/github/DimaKorshikov/ruspeller/blob/main/examples/notebooks/01_spellcheck_and_benchmarks.ipynb)) — состав трёхслойной модели, контрольные наборы и сравнение с конкурентами.

<details>
<summary>Структура репозитория</summary>

```text
ruspeller/
├── version.go         # Version (0.1.0), ABIVersion (1), ModelSchemaVersion (1)
├── doc.go             # GoDoc-документация пакета ruspell для pkg.go.dev
├── options.go         # Options, ProfileSafe/Balanced, Result, Correction, Manifest
├── memfs.go           # Потокобезопасная in-memory fs.FS (LoadMemory / LoadTable)
├── tokenizer.go       # Lossless UTF-8 токенизатор (URL, email, теги, знаки ЙЦУКЕН)
├── guard.go           # Zero-Harm защита (артикулы, числа+единицы, римские, регистр)
├── layout.go          # Детектор раскладки EN→RU и RU→EN с границами фраз и брендами
├── error_model.go     # Веса ошибок ЙЦУКЕН, русская фонетика, удвоения, ь/ъ
├── arena.go           # Плоские арены без GC, Bloom-фильтр и 48-битный compactValidSet
├── symspell.go        # Префиксный SymSpell (D<=2), Noisy Channel, повторы 3+
├── ruspell.go         # Engine, Load/LoadFS/LoadTable, WithWhitelist/WithOverrides, FixBatch
├── model/             # 3-слойная модель 2026.11.1 (unigrams, valid_words.fc.gz, manifest)
├── assets/            # Акварельная обложка cover.jpg и Light/Dark SVG-графики README
├── examples/          # 4 проверяемых Go-примера (01..04) и Colab-тетрадка notebooks/
├── benchmarks/        # eval_ruspell, compare_models.py, render_charts.py, RESULTS.md, results.json
├── tools/             # build_model.py, update_manifest.py и release_check.py
└── tests/             # tests/golden/ (layout, guardrails, typos, zero_harm) и test_examples.py
```

</details>

<details>
<summary>Проверка репозитория и воспроизведение замеров локально</summary>

<br />

```bash
git clone https://github.com/DimaKorshikov/ruspeller.git
cd ruspeller

# Полный набор проверок (версии, SHA-256 манифеста, go vet, go test -race, примеры и тетрадки)
make release-check-strict
make test

# Перегенерация Light/Dark SVG-графиков из benchmarks/results.json
make charts
```

</details>

---

## Границы проекта и документация

`ruspell` придерживается принципа «не делать монстра» внутри экосистемы [rulemma](https://github.com/DimaKorshikov/rulemma):
- **Внутри `ruspell`:** защита Zero-Harm, раскладка EN↔RU, опечатки (SymSpell + ЙЦУКЕН/фонетика + биграммы в `v0.2`), склейки/разрывы (`v0.2`), единый C-ABI (`v0.3`), Python/TS/PHP/.NET/JVM обёртки и WASM.
- **Вне `ruspell`:** морфология и склонение ([rulemma](https://github.com/DimaKorshikov/rulemma)), индексный фонетический матчинг справочников брендов ([rufuzzy](https://github.com/DimaKorshikov/rufuzzy)), нейросетевые трансформеры и стилистическая редактура.

Документация и исследования:
- [ROADMAP.md](ROADMAP.md) — этапы `v0.1.0` → `v1.0.0`, версионирование, публикация на PyPI / `conda-forge`, многоязычные обёртки и целевые критерии качества.
- [benchmarks/RESULTS.md](benchmarks/RESULTS.md) — полная таблица бенчмарков и сырые счётчики.
- [docs/research/2026-11-29-landscape-and-architecture.md](docs/research/2026-11-29-landscape-and-architecture.md) — разбор рынка, архитектуры `JamSpell`, Яндекс.Спеллера и выбора Go.
- [docs/research/2026-11-29-cross-language-competitors-and-bindings.md](docs/research/2026-11-29-cross-language-competitors-and-bindings.md) — карта конкурентов по 8 языкам и стратегия тонких биндингов.
- [CONTRIBUTING.md](CONTRIBUTING.md) — как добавить регрессионный тест или сообщить о ложной правке.
- [CHANGELOG.md](CHANGELOG.md) — история версий.

## Авторы, лицензия и происхождение модели

Авторы: **Коршиков Дмитрий и Gemini**. Официальный сайт экосистемы: [rulemma.ru](https://rulemma.ru/).

- **Исходный код `ruspell`:** лицензия MIT — см. [LICENSE](LICENSE).
- **Данные модели (`model/`):** метаданные происхождения зафиксированы в [model/manifest.json](model/manifest.json). Защитный фильтр чистых словоформ построен на канонической морфологии [OpenCorpora](https://opencorpora.org/) (`CC-BY-SA`, через `pymorphy3-dicts-ru`, без тегов `Erro`/`Dist`/`Abbr`), дополненной открытым слоем современной лексики 2018–2026 и единицами Unicode CLDR 49; веса частот получены из обезличенной агрегированной статистики письменной русской речи без включения сырых текстов.
