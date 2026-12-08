"""Build the clean 3-layer public unigram & Zero-Harm model for ruspell.

Design principles (Zero-Harm + strict license/data hygiene):
1. Layer 1 (unigrams.tsv.gz): Top-N clean Russian wordforms with aggregated written-text
   frequencies, strictly verified against canonical OpenCorpora morphology (pymorphy3-dicts-ru)
   plus a curated declarative list of modern 2018-2026 Russian words and SI/IT units.
   No raw texts, no noisy ASR transcripts, and no unverified typo keys enter this table.
2. Layer 2 (valid_words.tsv.gz): Verified canonical Russian inflected forms observed in
   written Russian beyond the top-N unigrams (plus all curated modern 2018-2026 forms),
   disjoint from unigrams.tsv.gz. Protects rare legitimate forms without bloating SymSpell.
3. Layer 3 (manifest.json): Schema version, SHA-256 checksums, entry counts, and explicit
   provenance/licensing metadata separating MIT code from dictionary/frequency sources.

Usage:
    .venv-bench/bin/python tools/build_model.py \
        --freq-tsv /path/to/written_freq.tsv \
        --modern-words-tsv /path/to/modern_ru_forms.tsv \
        --max-unigrams 65000 \
        --model-version 2026.11.2
"""
from __future__ import annotations

import argparse
import bisect
import gzip
import json
import math
import os
import re
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import update_manifest  # noqa: E402

ROOT = Path(__file__).resolve().parents[1]
MODEL_DIR = ROOT / "model"

CYR_RE = re.compile(r"^[а-я]{2,32}$")
HYPH_RE = re.compile(r"^[а-я]{1,20}-[а-я]{1,20}$")
SINGLE_RU_WORDS: frozenset[str] = frozenset({"в", "с", "к", "о", "у", "и", "а", "я"})
BIGRAM_NUM_TOKEN = "<num>"

# Explicit 64-step logarithmic quantization grid over [2, 10_000_000] (61 distinct discrete tiers).
# Every published unigram frequency is mapped to its nearest log10 tier so raw corpus counts
# are never exposed directly in the public model.
QUANT_GRID_STEPS = 64
QUANT_MIN_VALUE = 2
QUANT_MAX_VALUE = 10_000_000
QUANT_LEVELS: list[int] = sorted(
    {
        max(QUANT_MIN_VALUE, min(QUANT_MAX_VALUE, int(round(10.0 ** (7.0 * i / (QUANT_GRID_STEPS - 1))))))
        for i in range(QUANT_GRID_STEPS)
    }
)


def quantize_freq(raw: int) -> int:
    """Snap a raw positive frequency onto the nearest discrete log10 quantization tier."""
    if raw <= QUANT_LEVELS[0]:
        return QUANT_LEVELS[0]
    if raw >= QUANT_LEVELS[-1]:
        return QUANT_LEVELS[-1]
    idx = bisect.bisect_left(QUANT_LEVELS, raw)
    lo, hi = QUANT_LEVELS[idx - 1], QUANT_LEVELS[idx]
    if abs(math.log10(raw) - math.log10(lo)) <= abs(math.log10(hi) - math.log10(raw)):
        return lo
    return hi

# Opposing sanity checks enforced on every build:
# 1) Common real typos that MUST NEVER be protected as valid words.
MUST_NOT_BE_VALID = (
    "манитор",
    "аккамулятор",
    "кросовки",
    "телфон",
    "карова",
    "телеыон",
    "програма",
    "првиет",
    "велоспед",
    "караввай",
    "синхрафазатрон",
    "могозин",
    "извените",
    "симпотичный",
    "девченка",
    "приветт",
    "вобщем",
    "вообщем",
    "нащет",
    "ваще",
    "ничо",
    "канешна",
    "паетки",
    "проволка",
    "скороводка",
    "катридж",
    "утинный",
    "бируша",
    "бируши",
    "киссон",
    "инфрокрасный",
    "макасин",
    "макасины",
    "полу-литра",
    "полу-литру",
    "полу-литром",
    "полу-литре",
)

# 2) Valid classical, technical, and 2018-2026 modern Russian forms that MUST be known.
MUST_BE_VALID = (
    "монитор",
    "аккумулятор",
    "кроссовки",
    "телефон",
    "привет",
    "корова",
    "велосипед",
    "каравай",
    "синхрофазотрон",
    "программа",
    "магазин",
    "промпт",
    "промптов",
    "вайб",
    "вайбовый",
    "видос",
    "видосов",
    "рофлить",
    "скуф",
    "нейросети",
    "маркетплейс",
    "кэшбэк",
    "мегабайт",
    "килобайт",
    "гигагерц",
    "электросамокат",
    "кто-то",
    "что-то",
    "как-то",
    "из-за",
    "из-под",
    "по-другому",
    "по-настоящему",
    "полулитра",
    "полулитром",
    "мокасины",
    "подтоплений",
    "медуниверситета",
    "травмпункт",
    "медвуз",
)

# Extra curated SI/IT units (Unicode CLDR 49) & high-utility technical words
# that may be absent from older OpenCorpora snapshots.
BUILTIN_CLEAN_TECH_WORDS: dict[str, int] = {
    "килобайт": 250, "килобайта": 120, "килобайтов": 120,
    "мегабайт": 600, "мегабайта": 300, "мегабайтов": 300,
    "гигабайт": 800, "гигабайта": 400, "гигабайтов": 400,
    "терабайт": 500, "терабайта": 250, "терабайтов": 250,
    "килогерц": 200, "мегагерц": 350, "гигагерц": 450,
    "миллисекунда": 180, "миллисекунды": 180, "миллисекунд": 250,
    "микросекунда": 120, "микросекунд": 150, "наносекунд": 120,
    "килокалория": 150, "килокалорий": 300, "килоджоуль": 100,
    "нанометр": 120, "нанометров": 180, "миллиампер": 180,
    "электросамокат": 500, "электросамоката": 250, "электросамокатов": 250,
    "электросамокаты": 300, "смартфон": 2500, "смартфона": 1500,
    "смартфонов": 1500, "смартфоны": 1800, "видеокарта": 1200,
    "видеокарты": 1000, "видеокарт": 800, "кофемашина": 700,
    "кофемашины": 500, "повербанк": 180, "пауэрбанк": 180, "синхрофазотрон": 120, "нейросеть": 1500,
    "нейросети": 1800, "нейросетей": 1200, "нейросетям": 400,
    "маркетплейс": 1500, "маркетплейса": 900, "маркетплейсе": 1000,
    "маркетплейсов": 1100, "маркетплейсы": 1200, "кэшбэк": 900,
    "кэшбэка": 400, "кэшбэком": 500, "кешбэк": 700, "кешбэком": 400,
    "промпт": 600, "промпта": 300, "промпты": 500, "промптов": 500,
    "вайб": 500, "вайба": 250, "вайбовый": 250, "вайбовые": 250,
    "видос": 500, "видоса": 250, "видосы": 400, "видосов": 400,
    "рофлить": 250, "рофлит": 200, "скуф": 250, "скуфы": 200,
    "кринж": 400, "кринжовый": 200, "стример": 500, "стримеры": 400,
    "подкаст": 800, "подкаста": 400, "подкасты": 600, "подкастов": 500,
    "деплоить": 200, "задеплоили": 150, "пайплайн": 350, "пайплайне": 250,
    "комьюнити": 450, "селлер": 400, "селлеры": 350, "селлеров": 350,
    # Everyday modern Russian & general technical/household forms absent from older OpenCorpora snapshots
    "двухместный": 250, "двухместная": 200, "двухместное": 180, "двухместные": 200,
    "двухместного": 150, "двухместной": 150, "двухместных": 150, "двухместном": 120, "двухместным": 120,
    "трехместный": 200, "трехместная": 180, "трехместное": 150, "трехместные": 180,
    "трехместного": 120, "трехместной": 120, "трехместных": 120, "трехместном": 100, "трехместным": 100,
    "четырехместный": 150, "четырехместная": 120, "четырехместное": 100, "четырехместные": 150,
    "четырехместного": 100, "четырехместных": 100,
    "рейлинг": 220, "рейлинга": 120, "рейлинги": 180, "рейлингов": 120, "рейлингом": 100,
    "подворот": 150, "подворота": 120, "подворотом": 120, "подвороты": 120, "подворотов": 100,
    "падел": 250, "падела": 150, "паделу": 100, "паделом": 100,
    "молд": 180, "молда": 100, "молды": 150, "молдов": 120, "молдом": 100,
    "орегано": 150, "смарт": 320, "блэкаут": 330, "блэкаута": 120,
    "шоппер": 180, "шоппера": 100, "шопперы": 150, "шопперов": 100,
    "кушон": 150, "кушона": 100, "кушоны": 120,
    "муссовый": 120, "муссовая": 120, "муссовое": 100, "муссовые": 120,
    "стерка": 120, "стерки": 100, "стерку": 100,
    "секонд": 150, "секонда": 100, "секонды": 150, "секондов": 100,
    "декаль": 120, "декали": 120, "декалей": 100,
    "трегер": 100, "трегера": 80, "трегеры": 80,
    "контрол": 120, "плодово": 120,
    "самонадувающийся": 120, "самонадувающаяся": 100, "самонадувающиеся": 100,
    "солнцезащита": 180, "солнцезащиты": 120, "солнцезащитный": 180, "солнцезащитная": 150,
    "солнцезащитное": 120, "солнцезащитные": 180, "солнцезащитных": 120,
    "маслостанция": 150, "маслостанции": 120, "маслопресс": 150, "маслопресса": 100,
    "быстросъемный": 150, "быстросъемная": 150, "быстросъемное": 120, "быстросъемные": 150,
    "самоклеящаяся": 180, "самоклеящийся": 180, "самоклеящееся": 120, "самоклеящиеся": 180,
    # Everyday, technical, fishing, chemical & culinary Russian wordforms absent from older OpenCorpora snapshots
    "гелевый": 180, "гелевая": 150, "гелевое": 120, "гелевые": 180,
    "гелевого": 120, "гелевой": 120, "гелевых": 150, "гелевым": 100, "гелевыми": 120, "гелевом": 100,
    "воблер": 180, "воблера": 120, "воблеры": 180, "воблеров": 150,
    "воблером": 100, "воблере": 80, "воблерам": 80, "воблерами": 100, "воблерах": 80,
    "хелат": 180, "хелата": 120, "хелаты": 150, "хелатов": 120, "хелатом": 100,
    "хелатный": 150, "хелатная": 150, "хелатное": 100, "хелатные": 120,
    "хелатной": 120, "хелатного": 100, "хелатных": 100,
    "материнка": 180, "материнки": 150, "материнку": 120, "материнке": 120,
    "материнкой": 100, "материнок": 100,
    "стик": 180, "стика": 120, "стику": 100, "стике": 150, "стики": 180, "стиков": 150, "стиком": 100, "стикам": 80, "стиками": 100, "стиках": 80,
    "бады": 180, "бадов": 150, "бадами": 100, "бадах": 80,
    # Everyday household, kitchen, office & engineering Russian wordforms under-represented in news media
    "сковородка": 300, "сковородки": 300, "сковородку": 250, "сковородке": 200, "сковородкой": 200, "сковородок": 200,
    "картридж": 350, "картриджи": 300, "картриджа": 250, "картриджей": 250, "картриджем": 200,
    "картридже": 200, "картриджу": 150, "картриджам": 150, "картриджами": 150, "картриджах": 150,
    "утиный": 250, "утиная": 200, "утиное": 200, "утиные": 200, "утиного": 150, "утиной": 150,
    "утиных": 150, "утиным": 150, "утиными": 150, "утином": 150, "утиную": 150,
    "беруши": 300, "берушей": 200, "берушам": 120, "берушами": 150, "берушах": 120,
    "кессон": 250, "кессоны": 200, "кессона": 180, "кессонов": 180, "кессоном": 150,
    "кессоне": 150, "кессону": 120, "кессонами": 120, "кессонах": 120,
    "инфракрасный": 250, "инфракрасная": 200, "инфракрасное": 200, "инфракрасные": 200,
    "инфракрасного": 180, "инфракрасной": 180, "инфракрасных": 150, "инфракрасным": 150,
    "инфракрасными": 150, "инфракрасном": 150, "инфракрасную": 150, "инфракрасному": 150,
    "мокасин": 350, "мокасины": 550, "мокасина": 180, "мокасинов": 200, "мокасину": 150,
    "мокасином": 150, "мокасине": 150, "мокасинам": 150, "мокасинами": 150, "мокасинах": 150,
}

# Standard Russian abbreviations, units, currency, short everyday nouns, acronyms, and
# protective paradigms stored strictly in Layer 2 (valid_words) so they are 100% protected
# (and reported by InVocab) in both Safe and Balanced without evicting top-65k SymSpell targets.
BUILTIN_CLEAN_ABBREVS: tuple[str, ...] = (
    "руб", "коп", "тыс", "млн", "млрд", "трлн", "шт", "уп", "компл", "экз", "ед",
    "кб", "мб", "гб", "тб", "пб", "кбит", "мбит", "гбит", "кбс", "мбс", "гбс",
    "гц", "кгц", "мгц", "ггц", "вт", "квт", "мвт", "ма", "мач", "ач", "кв",
    "мг", "кг", "мкг", "мм", "см", "дм", "км", "мкм", "нм", "мл", "кл", "га", "квм",
    "мс", "мкс", "нс", "сек", "мин", "час", "сут", "дн", "нед", "мес", "гг", "вв",
    "стр", "рис", "табл", "гл", "разд", "ст", "пп", "пн", "вт", "ср", "чт", "пт", "сб", "вс",
    "янв", "фев", "мар", "апр", "июн", "июл", "авг", "сен", "сент", "окт", "ноя", "нояб", "дек",
    "ул", "пер", "пр", "просп", "наб", "бул", "шос", "оф", "корп", "эт", "под", "пос", "дер", "обл", "край", "рн",
    "тел", "факс", "доб", "моб", "гор", "им", "имени", "др", "пр", "тд", "тп", "см", "ср", "напр", "прим",
    "рф", "спб", "мск", "екб", "нск", "снг", "ес", "сша", "кнр", "оаэ", "оон", "воз", "мвф",
    "ооо", "оао", "зао", "пао", "ип", "ао", "нко", "фгуп", "муп", "гуп", "фгбу", "гбу", "мбу", "ано",
    "гост", "снип", "санпин", "ту", "тз", "кп", "фз", "гк", "тк", "нк", "ук", "коап", "жк", "ск", "апк", "гпк",
    "ндс", "ндфл", "усн", "инн", "кпп", "огрн", "огрнип", "бик", "снилс", "омс", "дмс", "осаго", "каско",
    "мрот", "мид", "грэс", "тэц", "аэс", "гэс", "рса", "нмиц", "цгмс", "угмс", "вциом",
    "мфц", "фнс", "цб", "цбр", "мвд", "мчс", "гибдд", "фсс", "пфр", "сфр", "фссп", "роскомнадзор",
    "вуз", "ссуз", "нии", "ран", "мгу", "спбгу", "вшэ", "мфти", "мгту", "ржд", "жкх", "тсж", "дтп",
    "пвх", "ушм", "дсп", "лдсп", "двп", "мдф", "осб", "гбц", "грм", "птф", "акб", "чпу", "бкд", "кмк", "смб",
    # Technical, electrical, automotive, medical, media & administrative Russian acronyms
    "мфу", "узо", "пгу", "риб", "ган", "сми", "риа", "доп", "тэн", "эва", "сип", "лэп", "жби",
    "озу", "пзу", "свч", "ибп", "гбо", "эбу", "двс", "акпп", "мкпп", "кпд",
    "лфк", "узи", "мрт", "экг", "орви", "орз", "жкт", "цнс", "црб", "гкб",
    "гто", "егэ", "огэ", "фсб", "фсо", "цод", "бпла", "эцп", "ккт", "офд", "эдо", "вэд", "оквэд", "октмо", "окпо",
    # Short everyday/culinary/sport Russian terms protected in Layer 2 without SymSpell hijack risk
    "бад", "бада", "бадом", "виб", "виба", "вибы", "вибов", "вибом", "вибами",
    "нори", "казы", "кроп", "кропа", "кропы",
    # Everyday, technical, financial & orthographic-variant paradigms absent from OpenCorpora 2015
    "фитинг", "фитинга", "фитингу", "фитингом", "фитинге",
    "фитинги", "фитингов", "фитингам", "фитингами", "фитингах",
    "фитинговый", "фитинговая", "фитинговое", "фитинговые",
    "фитингового", "фитинговой", "фитинговою", "фитинговых", "фитинговому",
    "фитинговым", "фитинговыми", "фитинговом", "фитинговую",
    "задвоить", "задвоил", "задвоила", "задвоило", "задвоили",
    "задвоит", "задвоят", "задвоим", "задвоите", "задвою", "задвоишь",
    "задвой", "задвойте", "задвоив", "задвоивши",
    "задвоиться", "задвоился", "задвоилась", "задвоилось", "задвоились",
    "задвоюсь", "задвоишься", "задвоится", "задвоимся", "задвоитесь", "задвоятся",
    "задвойся", "задвойтесь", "задвоившись",
    "задвоение", "задвоения", "задвоению", "задвоением", "задвоении",
    "задвоений", "задвоениям", "задвоениями", "задвоениях",
    "задвоенный", "задвоенная", "задвоенное", "задвоенные",
    "задвоенного", "задвоенной", "задвоенною", "задвоенных", "задвоенному",
    "задвоенным", "задвоенными", "задвоенном", "задвоенную",
    "задвоен", "задвоена", "задвоено", "задвоены",
    "акционный", "акционная", "акционное", "акционные",
    "акционного", "акционной", "акционною", "акционных", "акционному",
    "акционным", "акционными", "акционном", "акционную",
    "акционен", "акционна", "акционно", "акционны",
    "ритейл", "ритейла", "ритейлу", "ритейлом", "ритейле",
    "ритейлер", "ритейлера", "ритейлеру", "ритейлером", "ритейлере",
    "ритейлеры", "ритейлеров", "ритейлерам", "ритейлерами", "ритейлерах",
    "ритейловый", "ритейловая", "ритейловое", "ритейловые",
    "ритейлового", "ритейловой", "ритейловою", "ритейловых", "ритейловому",
    "ритейловым", "ритейловыми", "ритейловом", "ритейловую",
    "грейса", "грейсу", "грейсом", "грейсе",
    "грейсы", "грейсов", "грейсам", "грейсами", "грейсах",
    "грейсовый", "грейсовая", "грейсовое", "грейсовые",
    "грейсового", "грейсовой", "грейсовою", "грейсовых", "грейсовому",
    "грейсовым", "грейсовыми", "грейсовом", "грейсовую",
    # Dictionary solid ne- adverbs & frequent modern IT/editorial loanwords absent from OpenCorpora 2015
    "небыстро", "негладко", "неслабо", "нежирно", "незвонко", "непыльно", "несвежо",
    "нетепло", "нетяжело", "ненизко", "неузко", "немягко", "нежестко", "непусто", "некисло", "негорько",
    "ревью", "ревьюер", "ревьюера", "ревьюеру", "ревьюером", "ревьюере",
    "ревьюеры", "ревьюеров", "ревьюерам", "ревьюерами", "ревьюерах",
    "ревьюить", "ревьюил", "ревьюила", "ревьюили", "ревьюит", "ревьюят", "код-ревью",
    "превьюшка", "превьюшки", "превьюшку", "превьюшке", "превьюшкой", "превьюшек",
    "вьювер", "вьювера", "вьюверу", "вьювером", "вьювере", "вьюверы", "вьюверов",
    # Everyday colloquial noun "секонд" (second-hand shop) & encyclopedic surname "Моро"
    "секонд", "секонда", "секонду", "секондом", "секонде",
    "секонды", "секондов", "секондам", "секондами", "секондах",
    "секонд-хенд", "секонд-хенда", "секонд-хенду", "секонд-хендом", "секонд-хенде",
    "секонд-хенды", "секонд-хендов", "секонд-хендам", "секонд-хендами", "секонд-хендах",
    "моро",
    "ноэль",
    "арденны",
    # Audited everyday, technical, automotive, culinary, sport & modern IT paradigms (v0.5.1, Layer 2 only)
    "берц", "берца", "берцу", "берцем", "берце",
    "берцы", "берцев", "берцов", "берцам", "берцами", "берцах",
    "крабик", "крабика", "крабику", "крабиком", "крабике",
    "крабики", "крабиков", "крабикам", "крабиками", "крабиках",
    "стант", "станта", "станту", "стантом", "станте",
    "станты", "стантов", "стантам", "стантами", "стантах",
    "стантовый", "стантовая", "стантовое", "стантовые", "стантового", "стантовой", "стантовых",
    "бандо",
    "топинг", "топинга", "топингу", "топингом", "топинге",
    "топинги", "топингов", "топингам", "топингами", "топингах",
    "топпинг", "топпинга", "топпингу", "топпингом", "топпинге",
    "топпинги", "топпингов", "топпингам", "топпингами", "топпингах",
    "рубик", "рубика", "рубику", "рубиком", "рубике",
    "втирка", "втирки", "втирке", "втирку", "втиркой", "втиркою",
    "втирок", "втиркам", "втирками", "втирках",
    "мультиметр", "мультиметра", "мультиметру", "мультиметром", "мультиметре",
    "мультиметры", "мультиметров", "мультиметрам", "мультиметрами", "мультиметрах",
    "билед", "биледа", "биледу", "биледом", "биледе", "биледы", "биледов", "би-лед",
    "кодить", "кодишь", "кодит", "кодим", "кодите", "кодят",
    "кодил", "кодила", "кодило", "кодили", "кодь", "кодьте", "кодя", "кодящий",
    "покодить", "накодить",
    "ботанически",
    "прайм", "прайма", "прайму", "праймом", "прайме", "праймы", "праймов",
    "прайм-тайм", "прайм-тайма", "прайм-тайму", "прайм-таймом", "прайм-тайме",
    "решалы", "решале", "решалу", "решалой", "решалою", "решалам", "решалами", "решалах",
    "продакт", "продакта", "продакту", "продактом", "продакте",
    "продакты", "продактов", "продактам", "продактами", "продактах",
    "продакт-менеджер", "продакт-менеджера", "продакт-менеджеру", "продакт-менеджером",
    "продакт-менеджере", "продакт-менеджеры", "продакт-менеджеров",
    "войс", "войса", "войсу", "войсом", "войсе",
    "войсы", "войсов", "войсам", "войсами", "войсах",
    "войс-чат", "войс-чата", "войс-чате",
    # Public surnames well-attested in written Russian media (strictly Layer 2 only — see STRICT_LAYER2_SURNAMES)
    "маск", "маском",
    "мерц", "мерца", "мерцу", "мерцем", "мерце",
    "турлов", "турлова", "турлову", "турловым", "турлове",
    "бернем", "бернема", "бернему", "бернемом", "бернеме",
    # Audited everyday, culinary, chemical, orthographic & federal agency paradigms (v0.5.2, Layer 2 only)
    "подтоплений", "подтоплениям", "подтоплениями", "подтоплениях",
    "слеживание", "слеживания", "слеживанию", "слеживанием", "слеживании",
    "слеживаться", "слеживается", "слеживаются", "слеживался", "слеживалась", "слеживалось", "слеживались",
    "полулитр", "полулитра", "полулитру", "полулитром", "полулитре",
    "полулитры", "полулитров", "полулитрам", "полулитрами", "полулитрах",
    "мист", "миста", "мисту", "мистом", "мисте",
    "мисты", "мистов", "мистам", "мистами", "мистах",
    "начос", "начосы", "начосов", "начосам", "начосами", "начосах",
    "поке",
    "пеленальный", "пеленальная", "пеленальное", "пеленальные",
    "пеленального", "пеленальной", "пеленальною", "пеленальных", "пеленальному",
    "пеленальным", "пеленальными", "пеленальном", "пеленальную",
    "малат", "малата", "малату", "малатом", "малате", "малаты", "малатов",
    "глицинат", "глицината", "глицинату", "глицинатом", "глицинате",
    "бисглицинат", "бисглицината", "бисглицинату", "бисглицинатом", "бисглицинате",
    "таурат", "таурата", "таурату", "тауратом", "таурате",
    "треонат", "треоната", "треонату", "треонатом", "треонате",
    "оротат", "оротата", "оротату", "оротатом", "оротате",
    "пиколинат", "пиколината", "пиколинату", "пиколинатом", "пиколинате",
    "глюконат", "глюконата", "глюконату", "глюконатом", "глюконате",
    "лактат", "лактата", "лактату", "лактатом", "лактате",
    "аспартат", "аспартата", "аспартату", "аспартатом", "аспартате",
    "додавить", "додавлю", "додавишь", "додавит", "додавим", "додавите", "додавят",
    "додавил", "додавила", "додавило", "додавили", "додави", "додавив", "додавивши",
    "додавленный", "додавленная", "додавленное", "додавленные",
    "додавленного", "додавленной", "додавленных", "додавленному", "додавленным", "додавленными", "додавленном", "додавленную",
    "додавлен", "додавлена", "додавлено", "додавлены",
    "додавливать", "додавливаю", "додавливаешь", "додавливает", "додавливаем", "додавливаете", "додавливают",
    "додавливал", "додавливала", "додавливало", "додавливали", "додавливая",
    "росатом", "росатома", "росатому", "росатомом", "росатоме",
    "ростех", "ростеха", "ростеху", "ростехом", "ростехе",
    "росгвардия", "росгвардии", "росгвардию", "росгвардией", "росгвардиею",
    "росреестр", "росреестра", "росреестру", "росреестром", "росреестре",
    "росавиация", "росавиации", "росавиацию", "росавиацией", "росавиациею",
    "росстат", "росстата", "росстату", "росстатом", "росстате",
    "россельхознадзор", "россельхознадзора", "россельхознадзору", "россельхознадзором", "россельхознадзоре",
    "росмолодежь", "росмолодежи", "росмолодежью",
    "росфинмониторинг", "росфинмониторинга", "росфинмониторингу", "росфинмониторингом", "росфинмониторинге",
    "роструд", "роструда", "роструду", "рострудом", "роструде",
    "росморпорт", "росморпорта", "росморпорту", "росморпортом", "росморпорте",
    "росавтодор", "росавтодора", "росавтодору", "росавтодором", "росавтодоре",
    "росимущество", "росимущества", "росимуществу", "росимуществом", "росимуществе",
    "росприроднадзор", "росприроднадзора", "росприроднадзору", "росприроднадзором", "росприроднадзоре",
    "росрыболовство", "росрыболовства", "росрыболовству", "росрыболовством", "росрыболовстве",
    "россети", "россетей", "россетям", "россетями", "россетях",
    "росаккредитация", "росаккредитации", "росаккредитацию", "росаккредитацией",
    "ространснадзор", "ространснадзора", "ространснадзору", "ространснадзором", "ространснадзоре",
    "ростехнадзор", "ростехнадзора", "ростехнадзору", "ростехнадзором", "ростехнадзоре",
    "роспотребнадзор", "роспотребнадзора", "роспотребнадзору", "роспотребнадзором", "роспотребнадзоре",
    "роскомнадзора", "роскомнадзору", "роскомнадзором", "роскомнадзоре",
    "рособрнадзор", "рособрнадзора", "рособрнадзору", "рособрнадзором", "рособрнадзоре",
    # Audited compound medical, veterinary & educational nouns absent from OpenCorpora (v0.5.3, Layer 2 only)
    "медуниверситет", "медуниверситета", "медуниверситету", "медуниверситетом", "медуниверситете",
    "медуниверситеты", "медуниверситетов", "медуниверситетам", "медуниверситетами", "медуниверситетах",
    "травмпункт", "травмпункта", "травмпункту", "травмпунктом", "травмпункте",
    "травмпункты", "травмпунктов", "травмпунктам", "травмпунктами", "травмпунктах",
    "медвуз", "медвуза", "медвузу", "медвузом", "медвузе",
    "медвузы", "медвузов", "медвузам", "медвузами", "медвузах",
    "медколледж", "медколледжа", "медколледжу", "медколледжем", "медколледже",
    "медколледжи", "медколледжей", "медколледжам", "медколледжами", "медколледжах",
    "педколледж", "педколледжа", "педколледжу", "педколледжем", "педколледже",
    "педколледжи", "педколледжей", "педколледжам", "педколледжами", "педколледжах",
    "агроуниверситет", "агроуниверситета", "агроуниверситету", "агроуниверситетом", "агроуниверситете",
    "агроуниверситеты", "агроуниверситетов", "агроуниверситетам", "агроуниверситетами", "агроуниверситетах",
    "техуниверситет", "техуниверситета", "техуниверситету", "техуниверситетом", "техуниверситете",
    "техуниверситеты", "техуниверситетов", "техуниверситетам", "техуниверситетами", "техуниверситетах",
    "ветклиника", "ветклиники", "ветклинике", "ветклинику", "ветклиникой", "ветклиникою",
    "ветклиник", "ветклиникам", "ветклиниками", "ветклиниках",
    "ветстанция", "ветстанции", "ветстанцию", "ветстанцией", "ветстанциею",
    "ветстанций", "ветстанциям", "ветстанциями", "ветстанциях",
    "стоматклиника", "стоматклиники", "стоматклинике", "стоматклинику", "стоматклиникой", "стоматклиникою",
    "стоматклиник", "стоматклиникам", "стоматклиниками", "стоматклиниках",
    "онкоцентр", "онкоцентра", "онкоцентру", "онкоцентром", "онкоцентре",
    "онкоцентры", "онкоцентров", "онкоцентрам", "онкоцентрами", "онкоцентрах",
    "кардиоцентр", "кардиоцентра", "кардиоцентру", "кардиоцентром", "кардиоцентре",
    "кардиоцентры", "кардиоцентров", "кардиоцентрам", "кардиоцентрами", "кардиоцентрах",
    "психдиспансер", "психдиспансера", "психдиспансеру", "психдиспансером", "психдиспансере",
    "психдиспансеры", "психдиспансеров", "психдиспансерам", "психдиспансерами", "психдиспансерах",
    "наркодиспансер", "наркодиспансера", "наркодиспансеру", "наркодиспансером", "наркодиспансере",
    "наркодиспансеры", "наркодиспансеров", "наркодиспансерам", "наркодиспансерами", "наркодиспансерах",
    "медкарта", "медкарты", "медкарте", "медкарту", "медкартой", "медкартою",
    "медкарт", "медкартам", "медкартами", "медкартах",
    "медсправка", "медсправки", "медсправке", "медсправку", "медсправкой", "медсправкою",
    "медсправок", "медсправкам", "медсправками", "медсправках",
    "медстраховка", "медстраховки", "медстраховке", "медстраховку", "медстраховкой", "медстраховкою",
    "медстраховок", "медстраховкам", "медстраховками", "медстраховках",
    "медорганизация", "медорганизации", "медорганизацию", "медорганизацией", "медорганизациею",
    "медорганизаций", "медорганизациям", "медорганизациями", "медорганизациях",
    "санпропускник", "санпропускника", "санпропускнику", "санпропускником", "санпропускнике",
    "санпропускники", "санпропускников", "санпропускникам", "санпропускниками", "санпропускниках",
    "вк", "тг", "ютуб", "рутуб", "телега", "телеграм", "ватсап", "вайбер", "гугл", "яндекс",
    "авито", "сбер", "сбербанк", "втб", "тинькофф", "тбанк", "альфабанк", "вайлдберриз",
    "айфон", "айпад", "макбук", "андроид", "виндовс", "линукс", "гитхаб", "докер", "питон",
)

# Public surnames guaranteed to stay strictly in Layer 2 valid_words.fc.gz
# (never promoted into Layer 1 SymSpell unigrams even if overlapping with external lexicons).
STRICT_LAYER2_SURNAMES: tuple[str, ...] = (
    "маск", "маском",
    "мерц", "мерца", "мерцу", "мерцем", "мерце",
    "турлов", "турлова", "турлову", "турловым", "турлове",
    "бернем", "бернема", "бернему", "бернемом", "бернеме",
)


def norm_ru(w: str) -> str:
    return w.strip().lower().replace("ё", "е")


def load_freq_file(path: Path) -> dict[str, int]:
    opener = gzip.open if path.suffix == ".gz" else open
    freqs: dict[str, int] = {}
    with opener(path, "rt", encoding="utf-8") as f:
        for line in f:
            s = line.strip()
            if not s or s.startswith("#"):
                continue
            parts = s.split("\t") if "\t" in s else s.split()
            if not parts:
                continue
            w = norm_ru(parts[0])
            if not CYR_RE.match(w):
                continue
            try:
                c = int(parts[1]) if len(parts) > 1 else 1
            except ValueError:
                continue
            if c > freqs.get(w, 0):
                freqs[w] = c
    return freqs


def load_word_set(path: Path) -> set[str]:
    opener = gzip.open if path.suffix == ".gz" else open
    out: set[str] = set()
    with opener(path, "rt", encoding="utf-8") as f:
        for line in f:
            s = line.strip()
            if not s or s.startswith("#"):
                continue
            w = norm_ru(s.split("\t", 1)[0])
            if CYR_RE.match(w):
                out.add(w)
    return out


# Audited declinable Russian NOUN,Abbr lemmas extracted from OpenCorpora strictly into
# Layer 2 (valid_words) so forms like "вузов", "загсов", "гостов" are protected without
# entering Layer 1 SymSpell typo-target candidates.
CURATED_DECLINABLE_ABBR_LEMMAS: tuple[str, ...] = (
    "вуз",
    "загс",
    "гост",
    "мид",
    "омон",
    "мхат",
    "гитис",
    "гум",
    "спид",
    "гулаг",
    "санпин",
    "жэк",
    "бтр",
    "снип",
)


def collect_declinable_opencorpora_abbrs(
    morph: pymorphy3.MorphAnalyzer,
    lemmas: tuple[str, ...] = CURATED_DECLINABLE_ABBR_LEMMAS,
) -> set[str]:
    """Extract verified declinable NOUN,Abbr inflected forms from OpenCorpora for Layer 2 only.

    A candidate parse qualifies strictly when:
    - it is a dictionary-known parse (`is_known`), tagged `NOUN` and `Abbr`,
      without `Erro`, `Dist`, or `Fixd`;
    - its clean non-Erro/non-Dist/non-Fixd lexeme yields at least 2 distinct normalized
      Cyrillic surface forms AND at least 2 distinct `(case, number)` combinations
      (invariable tags reusing one surface across multiple cases are rejected).
    """
    out: set[str] = set()
    for raw_lemma in lemmas:
        lem = norm_ru(raw_lemma)
        if not CYR_RE.match(lem):
            continue
        for parse in morph.parse(lem):
            if not getattr(parse, "is_known", False):
                continue
            tag = parse.tag
            tag_str = str(tag)
            if "NOUN" not in tag_str or "Abbr" not in tag_str:
                continue
            if "Erro" in tag_str or "Dist" in tag_str or "Fixd" in tag_str:
                continue
            if norm_ru(parse.normal_form) != lem:
                continue
            surfaces: set[str] = set()
            gram_slots: set[tuple[str | None, str | None]] = set()
            for form in parse.lexeme:
                ftag = form.tag
                ftag_str = str(ftag)
                if "Erro" in ftag_str or "Dist" in ftag_str or "Fixd" in ftag_str:
                    continue
                nw = norm_ru(form.word)
                if not CYR_RE.match(nw):
                    continue
                surfaces.add(nw)
                gram_slots.add((getattr(ftag, "case", None), getattr(ftag, "number", None)))
            if len(surfaces) >= 2 and len(gram_slots) >= 2:
                out.update(surfaces)
    return out


def collect_all_clean_opencorpora(morph: pymorphy3.MorphAnalyzer) -> tuple[set[str], set[str]]:
    """Extract all canonical Russian inflected wordforms from OpenCorpora (pymorphy3-dicts-ru),
    strictly excluding Erro (typo), Dist (distorted), and Abbr entries.

    Returns (plain_cyrillic_words, hyphenated_cyrillic_words).
    """
    dic = morph.dictionary
    para_clean: dict[tuple[int, int], bool] = {}
    clean_words: set[str] = set()
    clean_hyph: set[str] = set()
    for w, (pid, idx) in dic.words.iteritems():
        nw = norm_ru(w)
        is_plain = bool(CYR_RE.match(nw))
        is_hyph = (not is_plain) and bool(HYPH_RE.match(nw))
        if not is_plain and not is_hyph:
            continue
        key = (pid, idx)
        ok = para_clean.get(key)
        if ok is None:
            tag = str(dic.build_tag_info(pid, idx))
            ok = ("Erro" not in tag) and ("Dist" not in tag) and ("Abbr" not in tag)
            para_clean[key] = ok
        if ok:
            if is_plain:
                clean_words.add(nw)
            else:
                clean_hyph.add(nw)
    return clean_words, clean_hyph


def partition_model_layers(
    primary_raw: dict[str, int],
    oc_clean: set[str],
    oc_hyph: set[str],
    oc_decl_abbr: set[str],
    modern_words: set[str],
    builtin_abbrevs: set[str],
    builtin_tech_floors: dict[str, int],
    blacklist: set[str],
    *,
    strict_layer2_forms: set[str] | None = None,
    max_unigrams: int,
    min_valid_count: int,
) -> tuple[list[tuple[str, int]], list[str], int]:
    """Partition verified vocabulary into Layer 1 (top-N SymSpell unigrams) and Layer 2
    (disjoint protective valid_words), strictly excluding `strict_layer2` forms (`oc_decl_abbr`
    outside `oc_clean`, plus explicit `strict_layer2_forms` such as public surnames) from Layer 1
    even when they also appear in `--modern-words-tsv` or `oc_clean` with high corpus frequency."""
    strict_layer2 = ((oc_decl_abbr - oc_clean) | (strict_layer2_forms or set())) - blacklist
    verified: dict[str, int] = {}
    rejected_non_oc = 0

    all_candidates = set(primary_raw.keys()) | modern_words
    for w in all_candidates:
        if w in blacklist or w in strict_layer2:
            continue
        p_cnt = primary_raw.get(w, 0)
        in_modern = w in modern_words

        if not in_modern and w not in oc_clean:
            rejected_non_oc += 1
            continue

        blended = p_cnt
        if in_modern:
            # Curated BUILTIN_CLEAN_TECH_WORDS keep explicit floors for SymSpell typo recovery;
            # external modern lexicon inflections enter Layer 1 only via actual corpus frequency
            # (otherwise protected in Layer 2 valid_words without evicting top-65k unigrams).
            blended = max(blended, builtin_tech_floors.get(w, 2))

        if blended >= min_valid_count or in_modern:
            verified[w] = quantize_freq(min(QUANT_MAX_VALUE, blended))

    # Deterministic sort: quantized freq DESC, word ASC
    ranked = sorted(verified.items(), key=lambda kv: (-kv[1], kv[0]))
    unigrams = ranked[:max_unigrams]
    unigram_set = {w for w, _ in unigrams}

    leaked_layer2 = sorted(unigram_set & strict_layer2)
    if leaked_layer2:
        raise ValueError(f"strict Layer-2 forms leaked into Layer 1 unigrams: {leaked_layer2[:5]}")

    valid_only_set = (
        oc_clean | oc_hyph | oc_decl_abbr | strict_layer2 | modern_words | builtin_abbrevs
    ) - unigram_set - blacklist
    valid_only = sorted(valid_only_set, key=lambda s: s.encode("utf-8"))
    return unigrams, valid_only, rejected_non_oc


def load_filtered_bigrams(
    path: Path,
    allowed_words: set[str],
    blacklist: set[str],
    *,
    min_count: int,
    max_bigrams: int,
) -> tuple[list[tuple[str, str, int]], int]:
    """Load aggregated written-Russian bigram counts, strictly filtering both tokens
    against the verified clean Russian vocabulary (+ single-letter prepositions/conjunctions
    and the <num> placeholder) and snapping counts onto QUANT_LEVELS."""
    opener = gzip.open if path.suffix == ".gz" else open
    best: dict[tuple[str, str], int] = {}
    rejected = 0
    with opener(path, "rt", encoding="utf-8") as f:
        for line in f:
            s = line.strip()
            if not s or s.startswith("#"):
                continue
            parts = s.split("\t")
            if len(parts) < 3:
                continue
            w1 = BIGRAM_NUM_TOKEN if parts[0] == BIGRAM_NUM_TOKEN else norm_ru(parts[0])
            w2 = BIGRAM_NUM_TOKEN if parts[1] == BIGRAM_NUM_TOKEN else norm_ru(parts[1])
            if w1 not in allowed_words or w2 not in allowed_words:
                rejected += 1
                continue
            if w1 in blacklist or w2 in blacklist:
                rejected += 1
                continue
            if w1 == BIGRAM_NUM_TOKEN and w2 == BIGRAM_NUM_TOKEN:
                rejected += 1
                continue
            try:
                c = int(parts[2])
            except ValueError:
                continue
            if c < min_count:
                continue
            pair = (w1, w2)
            if c > best.get(pair, 0):
                best[pair] = c

    ranked = sorted(best.items(), key=lambda kv: (-kv[1], kv[0][0], kv[0][1]))[:max_bigrams]
    quantized = [
        (w1, w2, quantize_freq(min(QUANT_MAX_VALUE, c)))
        for (w1, w2), c in ranked
    ]
    # Strictly ascending UTF-8 byte order on (w1, \x00, w2) for optimal gzip & O(1) uniqueness check in Go
    quantized.sort(key=lambda item: (item[0].encode("utf-8"), item[1].encode("utf-8")))
    return quantized, rejected


_GENERATED_MODEL_FILES = frozenset({
    "unigrams.tsv.gz",
    "unigrams.tsv",
    "valid_words.fc.gz",
    "valid_words.tsv.gz",
    "valid_words.tsv",
    "bigrams.tsv.gz",
    "bigrams.tsv",
    "manifest.json",
})
_EXTRA_MANIFEST_TABLES = frozenset({
    "whitelist.tsv.gz",
    "whitelist.tsv",
    "overrides.tsv.gz",
    "overrides.tsv",
})


def prepare_stage_extras(stage_dir: Path, out_dir: Path) -> dict[str, str]:
    """Copy preserved static files (LICENSE) and existing user overlay tables (whitelist/overrides)
    from out_dir into stage_dir BEFORE building manifest.json, so manifest.json always covers
    the complete final file set. Returns file_licenses entries for any copied overlay tables.
    """
    import shutil

    extra_licenses: dict[str, str] = {}
    out_resolved = out_dir.resolve()
    if not out_resolved.exists():
        return extra_licenses

    existing_file_licenses: dict[str, str] = {}
    old_manifest_path = out_resolved / "manifest.json"
    if old_manifest_path.is_file():
        try:
            old_data = json.loads(old_manifest_path.read_text(encoding="utf-8"))
            existing_file_licenses = dict((old_data.get("provenance") or {}).get("file_licenses") or {})
        except Exception:
            existing_file_licenses = {}

    for item in out_resolved.iterdir():
        if item.name in _GENERATED_MODEL_FILES or item.name.startswith(".build_"):
            continue
        dst = stage_dir / item.name
        if not dst.exists():
            if item.is_dir():
                shutil.copytree(item, dst)
            else:
                shutil.copy2(item, dst)
        if item.name in _EXTRA_MANIFEST_TABLES:
            extra_licenses[item.name] = existing_file_licenses.get(item.name, "Custom")
    return extra_licenses


def _linux_rename_exchange(path_a: Path, path_b: Path) -> None:
    """Atomically exchange two paths on the same filesystem via Linux renameat2(RENAME_EXCHANGE).

    Zero missing-path window even under SIGKILL. Raises OSError(ENOSYS/ENOTSUP) if unsupported.
    """
    import ctypes
    import errno as errno_mod

    if not sys.platform.startswith("linux"):
        raise OSError(errno_mod.ENOSYS, "renameat2 is Linux-only")
    libc = ctypes.CDLL(None, use_errno=True)
    fn = getattr(libc, "renameat2", None)
    if fn is None:
        raise OSError(errno_mod.ENOSYS, "libc.renameat2 unavailable")
    fn.argtypes = [ctypes.c_int, ctypes.c_char_p, ctypes.c_int, ctypes.c_char_p, ctypes.c_uint]
    fn.restype = ctypes.c_int
    AT_FDCWD = -100
    RENAME_EXCHANGE = 2
    rc = fn(AT_FDCWD, os.fsencode(path_a), AT_FDCWD, os.fsencode(path_b), RENAME_EXCHANGE)
    if rc != 0:
        err = ctypes.get_errno()
        raise OSError(err, os.strerror(err), str(path_a), None, str(path_b))


def publish_staged_model(
    stage_dir: Path,
    out_dir: Path,
    *,
    exchange_fn=None,
    rename_fn=None,
) -> str:
    """Publish a verified staged model directory into out_dir atomically.

    1. Preserves out_dir directory permissions (or sets 0o755 for a new directory) instead
       of leaking mkdtemp's restrictive 0o700 mode.
    2. When out_dir does not exist yet, publishes via a single atomic os.rename().
    3. When out_dir already exists, atomically exchanges stage_dir and out_dir in a single
       kernel renameat2(RENAME_EXCHANGE) call (zero missing-path window even under SIGKILL),
       then removes the swapped-out old directory now located at stage_dir.
    4. If atomic directory exchange is unsupported on the current OS/filesystem, fails loudly
       BEFORE touching out_dir so the existing model stays completely intact and loadable
       at out_dir (never performs a non-atomic two-rename swap that could disappear on SIGKILL).

    Returns 'rename_new' or 'rename_exchange'.
    """
    import errno as errno_mod
    import shutil
    import stat

    do_rename = rename_fn if rename_fn is not None else os.rename
    do_exchange = exchange_fn if exchange_fn is not None else _linux_rename_exchange
    out_resolved = out_dir.resolve()
    parent = out_resolved.parent
    parent.mkdir(parents=True, exist_ok=True)

    # Restore target directory mode before publishing (mkdtemp creates 0o700!)
    if out_resolved.exists():
        target_mode = stat.S_IMODE(out_resolved.stat().st_mode)
    else:
        target_mode = 0o755
    os.chmod(stage_dir, target_mode)

    if not out_resolved.exists():
        do_rename(stage_dir, out_resolved)
        return "rename_new"

    # Single atomic kernel syscall RENAME_EXCHANGE (zero missing-path window even under SIGKILL)
    try:
        do_exchange(stage_dir, out_resolved)
    except OSError as exc:
        if exc.errno in (errno_mod.ENOSYS, errno_mod.EINVAL, errno_mod.EOPNOTSUPP):
            raise OSError(
                exc.errno,
                f"atomic directory swap (renameat2 RENAME_EXCHANGE) unavailable for {out_resolved}; "
                "refusing non-atomic replacement so existing model remains intact",
                str(out_resolved),
            ) from exc
        raise
    # stage_dir now points to the previous out_dir; clean it up safely.
    shutil.rmtree(stage_dir, ignore_errors=True)
    return "rename_exchange"


def encode_front_coded(sorted_words: list[str]) -> bytes:
    """Front-code a sorted UTF-8 word list into compact human-auditable lines:
    '# front-coded-v1\\n' followed by '<shared_rune_prefix_len><suffix>\\n'.
    """
    out: list[str] = ["# front-coded-v1\n"]
    prev = ""
    for w in sorted_words:
        m = min(len(prev), len(w))
        p = 0
        while p < m and prev[p] == w[p]:
            p += 1
        out.append(f"{p}{w[p:]}\n")
        prev = w
    return "".join(out).encode("utf-8")


def main() -> int:
    parser = argparse.ArgumentParser(description="Build clean 3-layer ruspell model/")
    parser.add_argument("--freq-tsv", type=Path, required=True, help="Primary written-Russian frequency TSV")
    parser.add_argument("--modern-words-tsv", type=Path, default=None, help="Optional clean modern Russian 2018-2026 wordforms TSV")
    parser.add_argument("--modern-words-version", default="2026.12.10", help="Provenance version tag for rulemma modern Russian lexicon")
    parser.add_argument("--bigrams-tsv", type=Path, default=None, help="Optional aggregated written-Russian bigrams TSV (w1<TAB>w2<TAB>count)")
    parser.add_argument("--max-unigrams", type=int, default=65000, help="Max top unigrams in SymSpell delete index")
    parser.add_argument("--max-bigrams", type=int, default=500000, help="Max quantized bigrams in contextual LM")
    parser.add_argument("--min-bigram-count", type=int, default=20, help="Min raw corpus count for bigrams")
    parser.add_argument("--min-valid-count", type=int, default=2, help="Min corpus frequency for unigram candidates")
    parser.add_argument("--model-version", default=update_manifest.DEFAULT_MODEL_VERSION)
    parser.add_argument("--engine-min-version", default=None, help="Override engine_min_version (auto: 0.2.0 when bigrams included, else 0.1.0)")
    parser.add_argument("--out-dir", type=Path, default=MODEL_DIR)
    args = parser.parse_args()

    # Validate ALL explicitly provided input paths and SemVer constraints BEFORE reading OpenCorpora or touching out_dir!
    if not args.freq_tsv.is_file():
        print(f"[build_model] FAIL: --freq-tsv not found: {args.freq_tsv}", file=sys.stderr)
        return 1
    if args.modern_words_tsv is not None and not args.modern_words_tsv.is_file():
        print(f"[build_model] FAIL: --modern-words-tsv not found: {args.modern_words_tsv}", file=sys.stderr)
        return 1
    if args.bigrams_tsv is not None and not args.bigrams_tsv.is_file():
        print(f"[build_model] FAIL: --bigrams-tsv not found: {args.bigrams_tsv}", file=sys.stderr)
        return 1
    if args.engine_min_version is not None:
        required_min = "0.2.0" if args.bigrams_tsv is not None else "0.1.0"
        try:
            if update_manifest.compare_semver(args.engine_min_version, required_min) < 0:
                print(
                    f"[build_model] FAIL: --engine-min-version={args.engine_min_version!r} is lower than required {required_min!r}",
                    file=sys.stderr,
                )
                return 1
        except ValueError as exc:
            print(f"[build_model] FAIL: invalid --engine-min-version: {exc}", file=sys.stderr)
            return 1

    import pymorphy3

    morph = pymorphy3.MorphAnalyzer()
    print("[build_model] Extracting canonical OpenCorpora forms (excluding Erro/Dist/Abbr)...")
    oc_clean, oc_hyph = collect_all_clean_opencorpora(morph)
    oc_decl_abbr = collect_declinable_opencorpora_abbrs(morph)
    print(
        f"[build_model] Canonical OpenCorpora clean forms: {len(oc_clean):,} plain + "
        f"{len(oc_hyph):,} hyphenated (+ {len(oc_decl_abbr):,} declinable NOUN,Abbr Layer-2 forms)"
    )

    primary_raw = load_freq_file(args.freq_tsv)
    print(f"[build_model] Loaded primary raw frequencies: {len(primary_raw):,} tokens")

    modern_words: set[str] = set(BUILTIN_CLEAN_TECH_WORDS.keys())
    modern_words_loaded = False
    if args.modern_words_tsv and args.modern_words_tsv.exists():
        ext = load_word_set(args.modern_words_tsv)
        modern_words.update(ext)
        modern_words_loaded = True
        print(f"[build_model] Loaded clean modern 2018-2026 forms: {len(modern_words):,} total")

    # Reject any known typo from every input layer upfront and keep declinable NOUN,Abbr
    # forms strictly out of Layer 1 even when overlapping with --modern-words-tsv.
    blacklist = set(MUST_NOT_BE_VALID)
    unigrams, valid_only, rejected_non_oc = partition_model_layers(
        primary_raw=primary_raw,
        oc_clean=oc_clean,
        oc_hyph=oc_hyph,
        oc_decl_abbr=oc_decl_abbr,
        modern_words=modern_words,
        builtin_abbrevs=set(BUILTIN_CLEAN_ABBREVS),
        builtin_tech_floors=BUILTIN_CLEAN_TECH_WORDS,
        blacklist=blacklist,
        strict_layer2_forms=set(STRICT_LAYER2_SURNAMES),
        max_unigrams=args.max_unigrams,
        min_valid_count=args.min_valid_count,
    )
    unigram_set = {w for w, _ in unigrams}
    valid_only_set = set(valid_only)

    print(
        f"[build_model] Partitioned layers: Layer 1 unigrams={len(unigrams):,}, "
        f"Layer 2 valid_words={len(valid_only):,} "
        f"(rejected unverified/OOV/typo tokens: {rejected_non_oc:,})"
    )

    # Verify every emitted frequency strictly belongs to QUANT_LEVELS
    allowed_set = set(QUANT_LEVELS)
    bad_quant = [f for _, f in unigrams if f not in allowed_set]
    if bad_quant:
        print(f"[build_model] FAIL: non-quantized frequencies emitted: {bad_quant[:5]}", file=sys.stderr)
        return 1

    # Run opposing sanity assertions BEFORE writing files
    all_known = unigram_set | valid_only_set
    leaked_typos = [w for w in MUST_NOT_BE_VALID if w in all_known]
    if leaked_typos:
        print(f"[build_model] FAIL: typo words leaked into valid model: {leaked_typos}", file=sys.stderr)
        return 1
    missing_valid = [w for w in MUST_BE_VALID if w not in all_known]
    if missing_valid:
        print(f"[build_model] FAIL: required valid words missing from model: {missing_valid}", file=sys.stderr)
        return 1

    args.out_dir.resolve().parent.mkdir(parents=True, exist_ok=True)
    # Build and verify the entire model bundle in a sibling staging directory before publishing
    import shutil
    import tempfile

    def write_deterministic_gz(path: Path, payload: bytes) -> None:
        with path.open("wb") as raw_f:
            with gzip.GzipFile(filename="", mode="wb", fileobj=raw_f, compresslevel=9, mtime=0) as gz_f:
                gz_f.write(payload)

    bigrams: list[tuple[str, str, int]] = []
    if args.bigrams_tsv is not None:
        bigram_vocab = all_known | set(SINGLE_RU_WORDS) | {BIGRAM_NUM_TOKEN}
        bigrams, bi_rejected = load_filtered_bigrams(
            args.bigrams_tsv,
            bigram_vocab,
            blacklist,
            min_count=args.min_bigram_count,
            max_bigrams=args.max_bigrams,
        )
        if not bigrams:
            print(f"[build_model] FAIL: --bigrams-tsv yielded 0 valid bigrams: {args.bigrams_tsv}", file=sys.stderr)
            return 1
        bad_bi_q = [c for _, _, c in bigrams if c not in allowed_set]
        if bad_bi_q:
            print(f"[build_model] FAIL: non-quantized bigram frequencies emitted: {bad_bi_q[:5]}", file=sys.stderr)
            return 1
        print(f"[build_model] Quantized clean bigrams: {len(bigrams):,} (rejected non-vocab pairs: {bi_rejected:,})")

    stage_dir = Path(tempfile.mkdtemp(prefix=f".{args.out_dir.resolve().name}.stage_", dir=str(args.out_dir.resolve().parent)))
    try:
        st_uni = stage_dir / "unigrams.tsv.gz"
        st_val = stage_dir / "valid_words.fc.gz"
        st_bi = stage_dir / "bigrams.tsv.gz"

        write_deterministic_gz(st_uni, "".join(f"{w}\t{freq}\n" for w, freq in unigrams).encode("utf-8"))
        write_deterministic_gz(st_val, encode_front_coded(valid_only))
        if bigrams:
            write_deterministic_gz(
                st_bi,
                "".join(f"{w1}\t{w2}\t{c}\n" for w1, w2, c in bigrams).encode("utf-8"),
            )

        import importlib.metadata

        try:
            dict_pkg_ver = importlib.metadata.version("pymorphy3-dicts-ru")
        except Exception:
            dict_pkg_ver = "2.4.417150.4580142"

        # Preserve static files (LICENSE) and existing user overlay tables (whitelist/overrides)
        # BEFORE computing manifest.json so the manifest always matches the final directory!
        extra_licenses = prepare_stage_extras(stage_dir, args.out_dir)

        file_licenses = {
            "unigrams.tsv.gz": "CC-BY-SA-3.0",
            "valid_words.fc.gz": "CC-BY-SA-3.0",
        }
        if bigrams:
            file_licenses["bigrams.tsv.gz"] = "CC-BY-SA-3.0"
        file_licenses.update(extra_licenses)

        engine_min_ver = args.engine_min_version or ("0.2.0" if bigrams else "0.1.0")

        upstream_sources = [
            {
                "name": "OpenCorpora via pymorphy3-dicts-ru",
                "version": dict_pkg_ver,
                "license": "CC-BY-SA-3.0",
                "url": "https://opencorpora.org/",
                "package_url": "https://github.com/no-plagiarism/pymorphy3-dicts",
                "transformations": "Extracted canonical lowercase Cyrillic plain and hyphenated wordforms (ё->е), excluded Erro/Dist/Abbr from Layer 1 unigrams and explicit typo checklist entries; added verified declinable NOUN,Abbr paradigms strictly to Layer 2 valid_words",
            },
        ]
        if modern_words_loaded:
            upstream_sources.append(
                {
                    "name": "rulemma curated modern Russian 2018-2026 lexicon",
                    "version": args.modern_words_version,
                    "license": "MIT",
                    "url": "https://github.com/DimaKorshikov/rulemma",
                    "transformations": "Added clean modern technical and everyday Russian inflected forms",
                }
            )
        upstream_sources.extend(
            [
                {
                    "name": "Unicode CLDR SI/IT unit names",
                    "version": "49",
                    "license": "Unicode-3.0",
                    "url": "https://www.unicode.org/license.txt",
                    "transformations": "Selected Russian SI/IT unit forms and standard abbreviations",
                },
                {
                    "name": "Aggregated anonymized written-Russian unigram and bigram frequency counts",
                    "version": args.model_version,
                    "license": "Aggregated numeric statistics only (no raw texts, no ASR transcripts)",
                    "transformations": "Filtered strictly through clean OpenCorpora/modern vocabulary (+ single-letter RU function words and <num> numeric token for bigrams) and quantized onto 64-step log10 grid",
                },
            ]
        )

        provenance = {
            "code_license": "MIT",
            "model_data_license": "CC-BY-SA-3.0",
            "model_data_license_url": "https://creativecommons.org/licenses/by-sa/3.0/",
            "third_party_licenses_file": "THIRD_PARTY_LICENSES",
            "file_licenses": file_licenses,
            "upstream_sources": upstream_sources,
            "quantization": {
                "method": "log10-grid-v1",
                "grid_steps": QUANT_GRID_STEPS,
                "unique_levels": len(QUANT_LEVELS),
                "min_value": QUANT_LEVELS[0],
                "max_value": QUANT_LEVELS[-1],
                "levels": QUANT_LEVELS,
            },
            "valid_words_encoding": "front-coded-v1 (gzip-9)",
            "anti_typo_check": f"verified 0/{len(MUST_NOT_BE_VALID)} forbidden typos present; {len(MUST_BE_VALID)}/{len(MUST_BE_VALID)} required valid forms present",
            "max_unigrams": args.max_unigrams,
            "max_bigrams": len(bigrams),
            "min_valid_count": args.min_valid_count,
        }
        manifest = update_manifest.build_manifest(
            stage_dir,
            model_version=args.model_version,
            engine_min_version=engine_min_ver,
            provenance=provenance,
        )
        st_man = stage_dir / "manifest.json"
        st_man.write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

        # Publish the complete verified directory atomically (with automatic rollback on failure)
        publish_staged_model(stage_dir, args.out_dir)
    finally:
        if stage_dir.exists():
            shutil.rmtree(stage_dir, ignore_errors=True)

    uni_path = args.out_dir / "unigrams.tsv.gz"
    val_path = args.out_dir / "valid_words.fc.gz"
    bi_path = args.out_dir / "bigrams.tsv.gz"

    uni_kb = uni_path.stat().st_size / 1024
    val_kb = val_path.stat().st_size / 1024
    bi_kb = bi_path.stat().st_size / 1024 if bi_path.exists() else 0.0
    print(
        f"[build_model] DONE: unigrams={len(unigrams):,} ({uni_kb:.1f} KB), "
        f"valid_words={len(valid_only):,} ({val_kb:.1f} KB), "
        f"bigrams={len(bigrams):,} ({bi_kb:.1f} KB), "
        f"total={(uni_kb + val_kb + bi_kb)/1024:.2f} MiB"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
