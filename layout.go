package ruspell

import "strings"

// qwertyToJcuken maps standard US QWERTY runes to Russian ЙЦУКЕН runes.
var qwertyToJcuken = [128]rune{
	'`': 'ё', '~': 'Ё',
	'q': 'й', 'Q': 'Й',
	'w': 'ц', 'W': 'Ц',
	'e': 'у', 'E': 'У',
	'r': 'к', 'R': 'К',
	't': 'е', 'T': 'Е',
	'y': 'н', 'Y': 'Н',
	'u': 'г', 'U': 'Г',
	'i': 'ш', 'I': 'Ш',
	'o': 'щ', 'O': 'Щ',
	'p': 'з', 'P': 'З',
	'[': 'х', '{': 'Х',
	']': 'ъ', '}': 'Ъ',
	'a': 'ф', 'A': 'Ф',
	's': 'ы', 'S': 'Ы',
	'd': 'в', 'D': 'В',
	'f': 'а', 'F': 'А',
	'g': 'п', 'G': 'П',
	'h': 'р', 'H': 'Р',
	'j': 'о', 'J': 'О',
	'k': 'л', 'K': 'Л',
	'l': 'д', 'L': 'Д',
	';': 'ж', ':': 'Ж',
	'\'': 'э', '"': 'Э',
	'z': 'я', 'Z': 'Я',
	'x': 'ч', 'X': 'Ч',
	'c': 'с', 'C': 'С',
	'v': 'м', 'V': 'М',
	'b': 'и', 'B': 'И',
	'n': 'т', 'N': 'Т',
	'm': 'ь', 'M': 'Ь',
	',': 'б', '<': 'Б',
	'.': 'ю', '>': 'Ю',
}

// ConvertENToRU converts ASCII characters according to US QWERTY -> Russian ЙЦУКЕН.
// Characters outside the mapping are preserved as-is.
func ConvertENToRU(s string) string {
	var b strings.Builder
	b.Grow(len(s) * 2)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 128 && qwertyToJcuken[c] != 0 {
			b.WriteRune(qwertyToJcuken[c])
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// jcukenToQwerty maps Russian ЙЦУКЕН runes back to US QWERTY.
var jcukenToQwerty map[rune]byte

func init() {
	jcukenToQwerty = make(map[rune]byte, 70)
	for ch, ru := range qwertyToJcuken {
		if ru != 0 {
			jcukenToQwerty[ru] = byte(ch)
		}
	}
}

// ConvertRUToEN converts Cyrillic characters according to Russian ЙЦУКЕН -> US QWERTY.
func ConvertRUToEN(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if ch, ok := jcukenToQwerty[r]; ok {
			b.WriteByte(ch)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// layoutDecision holds the result of evaluating one token for EN->RU layout conversion.
type layoutDecision struct {
	convert                 bool
	strong                  bool // high confidence without sentence context
	ambiguous               bool // short/borderline token convertible only in EN->RU sentence context
	trailingPunctOnly       bool // converted only via trailing sentence punct ('.', ',', ';', ':') with no internal QWERTY punct
	enPlausibleCollision    bool // pure-ASCII English-plausible token (has EN vowel, no QWERTY punct) matching a Russian word
	shortVowellessCollision bool // 3-char pure-ASCII vowelless token matching a non-core Russian word (e.g. "xtr"->"чек")
	trimmedEnd              int  // byte length within tok.Text that is actually converted (keeps trailing real punct)
	converted               string
	confidence              float64
}

// evaluateLayoutToken evaluates whether an ASCII token was typed in wrong QWERTY layout.
func (e *Engine) evaluateLayoutToken(tok token, opts Options, textHasLower bool, model *unigramModel) layoutDecision {
	if opts.DisableLayout || opts.IgnoreLatin {
		return layoutDecision{}
	}
	if tok.Kind != tokWord {
		return layoutDecision{}
	}
	s := tok.Text
	if s == "" || !isAllASCII(s) || hasDigit(s) || strings.ContainsAny(s, "/+_#") {
		return layoutDecision{}
	}
	if !opts.CheckRomanNumerals && isRomanNumeralToken(s) {
		return layoutDecision{}
	}
	if isLatinInitialsOrDotAbbrev(s) {
		return layoutDecision{}
	}
	if opts.IgnoreUppercase && isAllUpperLetters(s) {
		return layoutDecision{}
	}

	// Candidate 1: strip trailing sentence punctuation (.,;:) so "ghbdtn," -> "привет" + ","
	// Candidate 2: keep full token so "[kt," -> "хлеб", "k.,k." -> "люблю", "gj;fkeqcnf" -> "пожалуйста"
	trimmedLen := len(s)
	for trimmedLen > 0 {
		last := s[trimmedLen-1]
		if last == '.' || last == ',' || last == ';' || last == ':' {
			trimmedLen--
		} else {
			break
		}
	}

	trimStr := s[:trimmedLen]
	if isLatinInitialsOrDotAbbrev(trimStr) {
		return layoutDecision{}
	}
	// Zero-Harm guard: short Latin ALL-CAPS acronyms (2..5 letters, e.g. "KFC", "BBC", "DST", "WBC", "BCG")
	// inside normal mixed-case text must NEVER be converted to Cyrillic layout.
	// Exception: tokens containing internal QWERTY layout punctuation (e.g. "YF,JH" -> "НАБОР",
	// "J,EDM" -> "ОБУВЬ") are never English acronyms and MUST still be evaluated.
	if textHasLower && len(trimStr) >= 2 && len(trimStr) <= 5 && isAllUpperLetters(trimStr) && !hasInternalQWERTYPunct(trimStr) {
		return layoutDecision{}
	}

	hasTrailingPunct := trimmedLen > 0 && trimmedLen < len(s)
	if hasTrailingPunct {
		trimLow := strings.ToLower(trimStr)
		hasInternalPunct := hasInternalQWERTYPunct(trimStr)
		// Zero-Harm guard: when the ONLY QWERTY layout punctuation in s is trailing sentence
		// punctuation ('.', ',', ';', ':'), NEVER swallow it to turn a protected/whitelisted
		// Latin word into Russian (e.g. "Key." -> "Луню", "Next." -> "Тучею", "Fit." -> "Ашею").
		if !hasInternalPunct {
			if _, isProt := protectedLatinWords[trimLow]; isProt {
				return layoutDecision{}
			}
			if e != nil && len(e.whitelist) > 0 {
				if _, ok := e.whitelist[trimLow]; ok {
					return layoutDecision{}
				}
			}
		}

		fullDec := e.scoreSingleLayout(s, model)
		trimDec := e.scoreSingleLayout(trimStr, model)

		// If full token maps to a known/core Russian word (e.g. "[kt," -> "хлеб", "k.,k." -> "люблю",
		// "rhfcbde." -> "красивую") and trimmed does NOT, prefer full — unless trimStr itself
		// looks like a plausible English word and the resulting Russian word is rare/non-core!
		fullKnown := isKnownLayoutRussian(fullDec.converted, model)
		trimKnown := isKnownLayoutRussian(trimDec.converted, model)
		if fullDec.convert && fullKnown && (!trimKnown || fullDec.confidence > trimDec.confidence+0.08) {
			if !hasInternalPunct && looksLikeEnglishOrBrand(trimLow) && englishBigramPlausibility(trimLow) >= 0.50 {
				fullNorm := normalizeKey(fullDec.converted)
				inUnigrams := false
				if _, ok := commonRussianLayoutWords[fullNorm]; ok {
					inUnigrams = true
				} else if model != nil && model.words != nil {
					if id, _, ok := model.words.lookup(fullNorm); ok && id != 0 {
						inUnigrams = true
					}
				}
				if !inUnigrams {
					return layoutDecision{
						ambiguous:         true,
						trailingPunctOnly: true,
						trimmedEnd:        len(s),
						converted:         fullDec.converted,
						confidence:        0.74,
					}
				}
			}
			fullDec.trimmedEnd = len(s)
			fullDec.trailingPunctOnly = !hasInternalPunct
			return fullDec
		}
		if trimDec.convert || trimDec.ambiguous {
			trimDec.trimmedEnd = trimmedLen
			return trimDec
		}
		// Zero-Harm guard: NEVER let trailing sentence punctuation (".", ",", ";", ":") turn a plausible
		// English/Latin word, brand, or short file/abbreviation ("Nettrader.", "hl.") into unknown Cyrillic!
		if !fullKnown {
			if _, isProt := protectedLatinWords[trimLow]; isProt || looksLikeEnglishOrBrand(trimLow) {
				return layoutDecision{}
			}
			// Require internal QWERTY layout punctuation inside trimStr itself if full form is OOV
			if !hasInternalPunct {
				return layoutDecision{}
			}
		}
		if fullDec.convert || fullDec.ambiguous {
			fullDec.trimmedEnd = len(s)
			fullDec.trailingPunctOnly = !hasInternalPunct
			return fullDec
		}
		return layoutDecision{}
	}

	dec := e.scoreSingleLayout(s, model)
	dec.trimmedEnd = len(s)
	return dec
}

// evaluateRUToENLayoutToken detects conservative Zero-Harm RU->EN keyboard layout mistakes
// (e.g. "руддщ цщкдв" -> "hello world", "знерщт" -> "python", "шзрщту" -> "iphone").
// It NEVER modifies known Russian words, whitelisted words, or phonotactically valid Russian OOV.
func (e *Engine) evaluateRUToENLayoutToken(tok token, opts Options, model *unigramModel) layoutDecision {
	if opts.DisableLayout || opts.DisableRUToENLayout {
		return layoutDecision{}
	}
	if tok.Kind != tokWord {
		return layoutDecision{}
	}
	s := tok.Text
	if s == "" || !isPureCyrillicWord(s) || strings.ContainsRune(s, '-') {
		return layoutDecision{}
	}
	if opts.IgnoreUppercase && isAllUpperLetters(s) {
		return layoutDecision{}
	}
	norm := normalizeKey(s)
	if len([]rune(norm)) < 3 {
		return layoutDecision{}
	}
	if e != nil && len(e.whitelist) > 0 {
		if _, ok := e.whitelist[norm]; ok {
			return layoutDecision{}
		}
	}
	if isKnownLayoutRussian(norm, model) {
		return layoutDecision{}
	}

	// Convert Cyrillic ЙЦУКЕН -> ASCII QWERTY
	converted := ConvertRUToEN(s)
	lowEN := strings.ToLower(converted)
	if !isPureLatinWord(lowEN) || strings.ContainsAny(lowEN, "-'") {
		return layoutDecision{}
	}
	// Require explicit hit in trusted English/tech/brand vocabulary so unknown Russian words
	// ("вайбовый", "промпты", "скуф") are NEVER mistakenly turned into Latin gibberish.
	if _, ok := protectedLatinWords[lowEN]; !ok {
		return layoutDecision{}
	}

	ruRunes := []rune(norm)
	// Reject if original Cyrillic already looks like a plausible Russian word
	if passesRussianPhonotactics(ruRunes) && russianBigramPlausibility(ruRunes) >= 0.45 {
		return layoutDecision{}
	}

	return layoutDecision{
		convert:    true,
		strong:     true,
		trimmedEnd: len(s),
		converted:  converted,
		confidence: 0.96,
	}
}

// isLatinInitialsOrDotAbbrev detects dot-separated single-letter Latin initials and abbreviations
// such as "C.H.", "B.C.", "U.S.A.", "P.S.", "e.g.", "i.e." so '.' is never misread as Cyrillic 'ю'.
func isLatinInitialsOrDotAbbrev(s string) bool {
	if len(s) < 3 || !strings.ContainsRune(s, '.') {
		return false
	}
	trimmed := strings.TrimSuffix(s, ".")
	parts := strings.Split(trimmed, ".")
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts {
		if len(p) != 1 || !isASCIILetter(rune(p[0])) {
			return false
		}
	}
	return true
}

func hasInternalQWERTYPunct(s string) bool {
	for i := 0; i < len(s); i++ {
		if isQWERTYLayoutPunct(rune(s[i])) {
			return true
		}
	}
	return false
}

func isHighFreqLayoutRussian(ruNorm string, model *unigramModel) bool {
	if _, ok := commonRussianLayoutWords[ruNorm]; ok {
		return true
	}
	if model != nil && model.words != nil {
		if id, f, ok := model.words.lookup(ruNorm); ok && id != 0 && f >= 500 {
			return true
		}
	}
	return false
}

// evaluateMixedScriptLayoutToken repairs a single mid-word keyboard layout switch
// (e.g. "Подарjxysq" -> "Подарочный") strictly when one side is pure Cyrillic, the other
// side is pure ASCII letters/QWERTY-layout-punct of length >= 3 (never 1-2 char lookalikes),
// and converting the ASCII segment yields a dictionary-verified Russian word (len >= 5).
func (e *Engine) evaluateMixedScriptLayoutToken(tok token, opts Options, model *unigramModel) layoutDecision {
	if opts.DisableLayout || opts.IgnoreLatin || model == nil || tok.Kind != tokWord {
		return layoutDecision{}
	}
	s := tok.Text
	if s == "" || hasDigit(s) || strings.ContainsAny(s, "-/+_\u2011") {
		return layoutDecision{}
	}
	if opts.IgnoreUppercase && isAllUpperLetters(s) {
		return layoutDecision{}
	}
	rs := []rune(s)
	if len(rs) < 5 {
		return layoutDecision{}
	}

	// Count Cyrillic <-> ASCII script transitions; require exactly ONE clean boundary switch.
	isCyr := func(r rune) bool { return isCyrillicLetter(r) }
	isAsc := func(r rune) bool { return isASCIILetter(r) || isQWERTYLayoutPunct(r) }

	transitions := 0
	prevKind := 0 // 1 = cyr, 2 = asc
	ascCount := 0
	cyrCount := 0
	for _, r := range rs {
		k := 0
		if isCyr(r) {
			k = 1
			cyrCount++
		} else if isAsc(r) {
			k = 2
			ascCount++
		} else {
			return layoutDecision{}
		}
		if prevKind != 0 && k != prevKind {
			transitions++
		}
		prevKind = k
	}
	if transitions != 1 || cyrCount < 2 || ascCount < 3 {
		return layoutDecision{}
	}

	var b strings.Builder
	b.Grow(len(s) + ascCount)
	for _, r := range rs {
		if isAsc(r) && r < 128 && qwertyToJcuken[r] != 0 {
			b.WriteRune(qwertyToJcuken[r])
		} else {
			b.WriteRune(r)
		}
	}
	cand := b.String()
	norm := normalizeKey(cand)
	if e != nil && len(e.whitelist) > 0 {
		if _, ok := e.whitelist[normalizeKey(s)]; ok {
			return layoutDecision{}
		}
	}
	if !model.isValid(norm) {
		return layoutDecision{}
	}
	return layoutDecision{
		convert:    true,
		strong:     true,
		trimmedEnd: len(s),
		converted:  preserveCase(s, strings.ToLower(cand)),
		confidence: 0.96,
	}
}

func isKnownLayoutRussian(ru string, model *unigramModel) bool {
	if ru == "" {
		return false
	}
	norm := normalizeKey(ru)
	if _, ok := commonRussianLayoutWords[norm]; ok {
		return true
	}
	if model != nil && model.isValid(norm) {
		return true
	}
	return false
}

func (e *Engine) scoreSingleLayout(raw string, model *unigramModel) layoutDecision {
	if raw == "" {
		return layoutDecision{}
	}
	lowASCII := strings.ToLower(raw)

	// Zero-Harm protection: user whitelist
	if e != nil && len(e.whitelist) > 0 {
		if _, ok := e.whitelist[lowASCII]; ok {
			return layoutDecision{}
		}
	}

	// Zero-Harm protection: known common English words & international brands
	if _, isEN := protectedLatinWords[lowASCII]; isEN {
		// Special case: very short ambiguous words like "in" ("шт"), "by" ("ин"), "no" ("тщ")
		// are protected unless explicitly in Russian context; never convert protected English words!
		return layoutDecision{}
	}

	// Single/two-letter tokens that are valid Russian prepositions/pronouns/particles in QWERTY
	// ("d"->"в", "c"->"с", "r"->"к", "b"->"и", "z"->"я", "e"->"у", "j"->"о", "yf"->"на", "yt"->"не", "lf"->"да", "gj"->"по", etc.)
	// Only convert in sentence context where neighboring tokens are strongly EN->RU.
	if len(lowASCII) <= 2 {
		if _, ok := shortAmbiguousENToRU[lowASCII]; ok {
			ru := ConvertENToRU(raw)
			return layoutDecision{
				ambiguous:  true,
				converted:  ru,
				confidence: 0.72,
			}
		}
		return layoutDecision{}
	}

	ru := ConvertENToRU(raw)
	ruNorm := normalizeKey(ru)
	ruRunes := []rune(ruNorm)

	// Hard Russian phonotactic veto: rejects impossible Russian outputs immediately
	// (protects virtually all English words & brands: apple->фззду, bosch->ищыср,
	// xiaomi->чшфщьш, iphone->шзрщту, samsung->ыфьыгтп, makita->ьфлшеф, madrid->ьфвкшв, etc.)
	if !passesRussianPhonotactics(ruRunes) {
		return layoutDecision{}
	}

	// Check if converted Russian word is known (built-in core Russian list or loaded model dictionary)
	ruKnown := isKnownLayoutRussian(ruNorm, model)

	// Check if raw ASCII looks like a plausible English word / Latin brand
	enPlausible := looksLikeEnglishOrBrand(lowASCII)

	// If the raw token contains internal QWERTY layout punctuation (;, ', [, ], ,, .)
	// AND passes Russian phonotactics (e.g. "gj;fkeqcnf"->"пожалуйста", "hf,jnf"->"работа",
	// "[jhjij"->"хорошо", "'nj"->"это", ";bpym"->"жизнь", "k.,k."->"люблю"),
	// it is almost certainly wrong Russian layout!
	hasLayoutPunct := false
	for i := 0; i < len(raw); i++ {
		if isQWERTYLayoutPunct(rune(raw[i])) {
			hasLayoutPunct = true
			break
		}
	}

	if hasLayoutPunct {
		// When CapsLock/Shift was active for all ASCII letters (e.g. "YF,JH", "VT,TKM", "J,EDM"),
		// normalize mapped lowercase punctuation runes (',' -> 'б') to uppercase so "YF,JH" -> "НАБОР".
		if isAllUpperLetters(raw) {
			ru = strings.ToUpper(ru)
		}
		// Zero-Harm invariant: converting any ASCII punctuation key into a Cyrillic letter
		// requires a verified known Russian word (loaded dictionary when model != nil, or
		// built-in commonRussianLayoutWords when model == nil). Unknown OOV outputs such as
		// `"Greige`, `<str`, `nbsp;The`, `result.jpg"`, `o'stin`, `b.well`, `dr.joys` return
		// an empty decision (never ambiguous, so adjacent EN->RU tokens cannot promote them).
		if ruKnown {
			return layoutDecision{convert: true, strong: true, converted: ru, confidence: 0.99}
		}
		return layoutDecision{}
	}

	// Count English vowels in raw ASCII
	enVowels := countEnglishVowels(lowASCII)
	ruBigramScore := russianBigramPlausibility(ruRunes)
	enBigramScore := englishBigramPlausibility(lowASCII)

	// Case 1: Converted Russian is a KNOWN valid Russian word
	if ruKnown {
		// Guard standalone 3-letter pure-ASCII tokens (e.g. "ctr" -> "сек", "gtx" -> "печ"):
		// only treat as standalone strong EN->RU when the mapped Russian word is high-frequency
		// (e.g. "как", "мир", "так", "дом", "что"), never a rare abbreviation like "сек".
		if len(lowASCII) == 3 && !isHighFreqLayoutRussian(ruNorm, model) {
			return layoutDecision{ambiguous: true, converted: ru, confidence: 0.74}
		}
		// Guard standalone 4-letter Latin tokens (both vowelless tech identifiers like "Fctl" -> "Асед"
		// and vowel-bearing English-plausible tokens/brands like "nerf" -> "тука"): when a model is
		// loaded, require the mapped 4-letter Russian word to appear in the frequency unigram table
		// (or core layout words), not a freq=0 archaic/name valid_words collision.
		if len(lowASCII) == 4 && (enVowels == 0 || enPlausible) && model != nil && model.words != nil {
			if _, ok := commonRussianLayoutWords[ruNorm]; !ok {
				if id, _, ok := model.words.lookup(ruNorm); !ok || id == 0 {
					return layoutDecision{
						ambiguous:            true,
						enPlausibleCollision: enPlausible && enVowels > 0,
						converted:            ru,
						confidence:           0.74,
					}
				}
			}
		}
		// If raw ASCII has zero English vowels (e.g. "ghbdtn", "vbh", "rfr", "ltlf", "crjkmrj", "nfr")
		// or fails English phonotactics -> rock-solid EN->RU!
		// Non-core 3-char vowelless codes (e.g. "xtr"->"чек") are tagged so clause-level Latin
		// model lists (", xtr, deore xt", "shimano xtr") can suppress false flips without hurting
		// standalone "xtr"->"чек" or strong EN->RU sequences ("fg brc pthrfkj").
		if enVowels == 0 || !enPlausible {
			shortVowelless := false
			if len(lowASCII) == 3 && enVowels == 0 && !strings.ContainsRune(lowASCII, '-') {
				if _, isCore := commonRussianLayoutWords[ruNorm]; !isCore {
					shortVowelless = true
				}
			}
			return layoutDecision{
				convert:                 true,
				strong:                  true,
				shortVowellessCollision: shortVowelless,
				converted:               ru,
				confidence:              0.98,
			}
		}
		// If raw ASCII has English vowels AND plausible English/brand phonotactics (e.g. "keys" -> "луны"),
		// mark enPlausibleCollision so clause-level Latin neighbors cancel false phrase-internal flips.
		if ruBigramScore >= 0.65 && enBigramScore < 0.40 {
			return layoutDecision{convert: true, strong: true, enPlausibleCollision: true, converted: ru, confidence: 0.95}
		}
		// Borderline collision (e.g., short 4+ letter word that looks plausible in both)
		if len(lowASCII) >= 4 && ruBigramScore > enBigramScore+0.25 {
			return layoutDecision{convert: true, strong: true, enPlausibleCollision: true, converted: ru, confidence: 0.88}
		}
		// Could still be converted in strong EN->RU sentence context
		if ruBigramScore > enBigramScore {
			return layoutDecision{ambiguous: true, enPlausibleCollision: true, converted: ru, confidence: 0.75}
		}
		return layoutDecision{}
	}

	// Case 2: Converted Russian is NOT in dictionary (e.g., no model loaded yet or inflected/typo Russian word)
	// Never turn hyphenated OOV ASCII tokens ("tp-cd" -> "ез-св", "li-i", "cnt-ptr") into unknown
	// Cyrillic; verified hyphenated Russian words ("rnj-nj" -> "кто-то", "bp-pf" -> "из-за",
	// "gj-heccrb" -> "по-русски") resolve through Case 1 (ruKnown).
	if strings.ContainsRune(lowASCII, '-') {
		return layoutDecision{}
	}
	// When a dictionary model is loaded, short 3- and 4-char OOV ASCII tokens ("cvt" -> "сме",
	// "dpf" -> "вза", "nbsp", "Tctl", "Ctrl") must return empty (never ambiguous), preventing
	// Pass 2 promotion beside a single wrong-layout Russian word (e.g. "cvt fe regbnm").
	if model != nil && len(lowASCII) <= 4 {
		return layoutDecision{}
	}
	// Require VERY strong evidence (len >= 4) so standalone 3-letter Latin acronyms ("gtx", "rtx", "ssd")
	// are NEVER turned into OOV Cyrillic!
	// When a full dictionary model IS loaded, standalone 4-letter vowelless Latin tokens ("nbsp", "Tctl",
	// "Ctrl", "Nvme", "Grpc", "Xlsx") that do not map to any known Russian word are downgraded to
	// ambiguous so they never corrupt technical abbreviations/HTML identifiers outside EN->RU context.
	if !enPlausible && enVowels == 0 && len(ruRunes) >= 4 && hasRussianVowel(ruRunes) && ruBigramScore >= 0.60 {
		if model != nil && len(ruRunes) == 4 {
			return layoutDecision{ambiguous: true, converted: ru, confidence: 0.74}
		}
		return layoutDecision{convert: true, strong: true, converted: ru, confidence: 0.92}
	}
	// Longer word (>= 5 chars) with terrible English phonotactics & strong Russian bigrams
	// (e.g. "ntktajy" -> "телефон", "ghjuhfvvf" -> "программа", "regbnm" -> "купить")
	if len(lowASCII) >= 5 && !enPlausible && hasRussianVowel(ruRunes) &&
		ruBigramScore >= 0.65 && enBigramScore < 0.35 {
		return layoutDecision{convert: true, strong: true, converted: ru, confidence: 0.90}
	}
	// 4-char word with impossible English cluster & strong Russian bigrams (e.g. "ltlf", "rfhn" in no-model mode)
	if len(lowASCII) == 4 && !enPlausible && hasRussianVowel(ruRunes) &&
		ruBigramScore >= 0.70 && enBigramScore < 0.25 {
		if model != nil {
			return layoutDecision{ambiguous: true, converted: ru, confidence: 0.74}
		}
		return layoutDecision{convert: true, strong: true, converted: ru, confidence: 0.86}
	}
	// Context-assisted fallback for 3+ char words with good Russian bigrams when surrounded by strong EN->RU
	if len(lowASCII) >= 3 && hasRussianVowel(ruRunes) && ruBigramScore >= 0.62 && enBigramScore < 0.35 {
		return layoutDecision{ambiguous: true, converted: ru, confidence: 0.74}
	}

	return layoutDecision{}
}

func isRussianVowel(r rune) bool {
	switch r {
	case 'а', 'е', 'ё', 'и', 'о', 'у', 'ы', 'э', 'ю', 'я':
		return true
	}
	return false
}

func hasRussianVowel(rs []rune) bool {
	for _, r := range rs {
		if isRussianVowel(r) {
			return true
		}
	}
	return false
}

// passesRussianPhonotactics rejects strings that violate basic Russian orthographic/phonotactic rules.
func passesRussianPhonotactics(rs []rune) bool {
	n := len(rs)
	if n == 0 {
		return false
	}
	// Russian words never start with ь, ъ, ы (ignoring exotic toponyms), nor end with ъ.
	if rs[0] == 'ь' || rs[0] == 'ъ' || rs[0] == 'ы' {
		return false
	}
	if rs[n-1] == 'ъ' {
		return false
	}

	consRun := 0
	vowelRun := 0
	for i, r := range rs {
		if !isCyrillicLetter(r) && r != '-' {
			return false
		}
		if r == '-' {
			consRun = 0
			vowelRun = 0
			continue
		}
		if isRussianVowel(r) {
			vowelRun++
			consRun = 0
			if vowelRun >= 4 {
				return false
			}
		} else {
			consRun++
			vowelRun = 0
			// 5+ consonants in a row (excluding rare words like "взгляд" = 4, "контрстрайк" = 5)
			if consRun >= 5 {
				return false
			}
		}

		if i == 0 {
			continue
		}
		prev := rs[i-1]

		// ь and ъ never follow a vowel or each other
		if (r == 'ь' || r == 'ъ') && (isRussianVowel(prev) || prev == 'ь' || prev == 'ъ' || prev == 'й') {
			return false
		}
		// ъ can only precede е, ё, ю, я (e.g. съесть, объявление)
		if prev == 'ъ' && r != 'е' && r != 'ё' && r != 'ю' && r != 'я' {
			return false
		}
		// Impossible Russian orthography pairs (жи/ши, ча/ща, чу/щу + impossible clusters)
		if (prev == 'ж' || prev == 'ш' || prev == 'ч' || prev == 'щ') && (r == 'ы' || r == 'я' || r == 'ю') {
			return false
		}
		if prev == 'ц' && (r == 'ю' || r == 'я' || r == 'ь') {
			return false
		}
		// Rare/impossible doubled letters
		if prev == r && (r == 'щ' || r == 'ы' || r == 'й' || r == 'э' || r == 'ъ' || r == 'ь' || r == 'х' || r == 'ц' || r == 'ш' || r == 'ч') {
			return false
		}
		// Impossible consonant pairs produced by English words (e.g. "o"->"щ" creates фщ, пщ, цщ, дщ, вщ, зщ)
		if r == 'щ' && (prev == 'ф' || prev == 'п' || prev == 'ц' || prev == 'г' || prev == 'к' || prev == 'х' || prev == 'й' || prev == 'ь' || prev == 'д' || prev == 'з' || prev == 'в') {
			return false
		}
		if prev == 'щ' && (r == 'ф' || r == 'п' || r == 'ц' || r == 'к' || r == 'г' || r == 'х' || r == 'з' || r == 'д' || r == 'в' || r == 'б' || r == 'с' || r == 'т' || r == 'р' || r == 'л' || r == 'м') {
			return false
		}
		// "a"->"ф": Russian almost never has ф followed by з, ж, ш, щ, ц, ч, ь
		if prev == 'ф' && (r == 'з' || r == 'ж' || r == 'ш' || r == 'щ' || r == 'ц' || r == 'ч' || r == 'ь' || r == 'й' || r == 'г' || r == 'д') {
			return false
		}
		// "s"->"ы" followed by impossible clusters (ыф, ыш, ыщ, ыь, ыэ)
		if prev == 'ы' && (r == 'ф' || r == 'щ' || r == 'э' || r == 'ы' || r == 'ь' || r == 'ъ') {
			return false
		}
		// 'ы' never follows a Russian vowel, soft/hard sign, or 'й' (0/65k unigrams;
		// blocks EN->RU artifacts like "nbsp;The"->"тиызжеру", "result.jpg"->"куыгде", "o'stin"->"щэыешт").
		if r == 'ы' && (isRussianVowel(prev) || prev == 'ь' || prev == 'ъ' || prev == 'й') {
			return false
		}
		// 'э' never follows 'щ', 'ц', 'ь', 'ъ', or 'й' (0/65k unigrams; blocks "o'stin"->"щэыешт").
		if r == 'э' && (prev == 'щ' || prev == 'ц' || prev == 'ь' || prev == 'ъ' || prev == 'й') {
			return false
		}
	}

	// Single-consonant-only multi-char word (except valid short Russian prepositions checked elsewhere)
	if n >= 3 && !hasRussianVowel(rs) {
		return false
	}
	return true
}

func countEnglishVowels(s string) int {
	cnt := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case 'a', 'e', 'i', 'o', 'u', 'y':
			cnt++
		}
	}
	return cnt
}

// looksLikeEnglishOrBrand checks whether an ASCII lowercase string has plausible
// English/international Latin phonotactics (protects unknown brands too!).
func looksLikeEnglishOrBrand(s string) bool {
	if len(s) == 0 {
		return false
	}
	vowels := 0
	consRun := 0
	maxConsRun := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '-' || c == '\'' {
			consRun = 0
			continue
		}
		if c < 'a' || c > 'z' {
			return false
		}
		if c == 'a' || c == 'e' || c == 'i' || c == 'o' || c == 'u' || c == 'y' {
			vowels++
			consRun = 0
		} else {
			consRun++
			if consRun > maxConsRun {
				maxConsRun = consRun
			}
		}
	}
	if vowels == 0 {
		return false
	}
	if maxConsRun >= 5 {
		return false
	}
	// Reject glaring non-English consonant clusters typical of QWERTY Russian
	// (e.g. ghb, bdt, rfr, ltl, tkt, gjk, crj, jnf, yjd, djg, gbn, bnm, vbh, zyx)
	if maxConsRun >= 4 {
		// English allows very few 4-consonant clusters (e.g. nstr, ngth, mpts, rsch, schm)
		allowed := strings.Contains(s, "str") || strings.Contains(s, "sch") ||
			strings.Contains(s, "ght") || strings.Contains(s, "chr") ||
			strings.Contains(s, "thr") || strings.Contains(s, "spr") ||
			strings.Contains(s, "scr") || strings.Contains(s, "spl") ||
			strings.Contains(s, "tch") || strings.Contains(s, "nch") ||
			strings.Contains(s, "rch") || strings.Contains(s, "mph") ||
			strings.Contains(s, "nth") || strings.Contains(s, "rth") ||
			strings.Contains(s, "lth") || strings.Contains(s, "rst") ||
			strings.Contains(s, "nst") || strings.Contains(s, "pst") ||
			strings.Contains(s, "ckp") || strings.Contains(s, "cks") ||
			strings.Contains(s, "dge") || strings.Contains(s, "ght")
		if !allowed {
			return false
		}
	}
	// Check impossible English bigrams strongly indicative of QWERTY Russian
	for i := 0; i+1 < len(s); i++ {
		bg := s[i : i+2]
		if _, bad := impossibleEnglishBigrams[bg]; bad {
			return false
		}
	}
	return true
}

func russianBigramPlausibility(rs []rune) float64 {
	if len(rs) < 2 {
		return 0
	}
	hits := 0
	total := 0
	for i := 0; i+1 < len(rs); i++ {
		if rs[i] == '-' || rs[i+1] == '-' {
			continue
		}
		total++
		pair := string([]rune{rs[i], rs[i+1]})
		if _, ok := commonRussianBigrams[pair]; ok {
			hits++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(hits) / float64(total)
}

func englishBigramPlausibility(s string) float64 {
	if len(s) < 2 {
		return 0
	}
	hits := 0
	total := 0
	for i := 0; i+1 < len(s); i++ {
		a, b := s[i], s[i+1]
		if a < 'a' || a > 'z' || b < 'a' || b > 'z' {
			continue
		}
		total++
		if _, ok := commonEnglishBigrams[s[i:i+2]]; ok {
			hits++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(hits) / float64(total)
}

// impossibleEnglishBigrams are 2-letter ASCII pairs that almost never appear in English
// or international brand names, yet occur constantly in QWERTY-typed Russian.
var impossibleEnglishBigrams = map[string]struct{}{
	"gj": {}, "jg": {}, "vj": {}, "jv": {}, "fj": {}, "jf": {}, "kj": {}, "jk": {},
	"lj": {}, "jl": {}, "nj": {}, "jn": {}, "hj": {}, "jh": {}, "rj": {}, "jr": {},
	"tj": {}, "jt": {}, "bj": {}, "jb": {}, "cj": {}, "jc": {}, "dj": {}, "jd": {},
	"mj": {}, "jm": {}, "pj": {}, "jp": {}, "qj": {}, "jq": {}, "sj": {}, "js": {},
	"wj": {}, "jw": {}, "xj": {}, "jx": {}, "yj": {}, "jy": {}, "zj": {}, "jz": {},
	"fq": {}, "qf": {}, "gq": {}, "qg": {}, "hq": {}, "qh": {}, "kq": {}, "qk": {},
	"lq": {}, "ql": {}, "mq": {}, "qm": {}, "nq": {}, "qn": {}, "pq": {}, "qp": {},
	"rq": {}, "qr": {}, "tq": {}, "qt": {}, "vq": {}, "qv": {}, "wq": {}, "qw": {},
	"xq": {}, "qx": {}, "yq": {}, "qy": {}, "zq": {}, "qz": {},
	"vf": {}, "fv": {}, "vb": {}, "bv": {}, "vg": {}, "gv": {}, "vh": {}, "hv": {},
	"vk": {}, "kv": {}, "vl": {}, "vm": {}, "vn": {}, "vp": {}, "vt": {}, "vw": {},
	"vx": {}, "vz": {}, "zv": {}, "bx": {}, "xb": {}, "cx": {}, "dx": {}, "fx": {},
	"gx": {}, "hx": {}, "kx": {}, "lx": {}, "mx": {}, "nx": {}, "px": {}, "rx": {},
	"sx": {}, "tx": {}, "wx": {}, "zx": {}, "xz": {},
	"fz": {}, "zf": {}, "gz": {}, "zg": {}, "hz": {}, "zh": {}, "kz": {}, "zk": {},
	"lz": {}, "mz": {}, "nz": {}, "pz": {}, "rz": {}, "tz": {}, "wz": {},
	"bn": {}, "nb": {}, "bm": {}, "bg": {}, "gb": {}, "bk": {}, "kb": {}, "bp": {},
	"fb": {}, "bf": {}, "fk": {}, "kf": {}, "fm": {}, "fn": {}, "fp": {}, "fw": {},
	"gc": {}, "cg": {}, "gd": {}, "dg": {}, "gk": {}, "kg": {}, "gp": {}, "pg": {},
	"gt": {}, "tg": {}, "gw": {}, "wg": {}, "hb": {}, "bh": {}, "hc": {}, "hd": {},
	"hf": {}, "hg": {}, "hk": {}, "hl": {}, "hm": {}, "hn": {}, "hp": {}, "hr": {},
	"ht": {}, "hw": {}, "kd": {}, "dk": {}, "km": {}, "kp": {}, "kr": {}, "kt": {},
	"lb": {}, "lc": {}, "lf": {}, "lg": {}, "lh": {}, "lk": {}, "lm": {}, "ln": {},
	"lp": {}, "lr": {}, "lt": {}, "lw": {}, "md": {}, "mf": {}, "mg": {}, "mh": {},
	"mk": {}, "ml": {}, "mn": {}, "mr": {}, "mt": {}, "mw": {}, "nf": {}, "nh": {},
	"nk": {}, "nl": {}, "nm": {}, "np": {}, "nr": {}, "nw": {}, "pb": {}, "pc": {},
	"pd": {}, "pf": {}, "pk": {}, "pm": {}, "pn": {}, "pw": {}, "rb": {}, "rc": {},
	"rf": {}, "rg": {}, "rh": {}, "rk": {}, "rl": {}, "rm": {}, "rn": {}, "rp": {},
	"rw": {}, "sb": {}, "sd": {}, "sf": {}, "sg": {}, "sr": {}, "sv": {}, "tb": {},
	"tc": {}, "td": {}, "tf": {}, "tk": {}, "tl": {}, "tm": {}, "tn": {}, "tp": {},
	"wb": {}, "wc": {}, "wd": {}, "wf": {}, "wh": {}, "wk": {}, "wl": {}, "wm": {},
	"wn": {}, "wp": {}, "wr": {}, "wt": {}, "yb": {}, "yc": {}, "yd": {}, "yf": {},
	"yg": {}, "yh": {}, "yk": {}, "yl": {}, "ym": {}, "yn": {}, "yp": {}, "yr": {},
	"ys": {}, "yt": {}, "yv": {}, "yw": {},
}

// Wait: refine impossibleEnglishBigrams in init() to remove any pairs that DO appear in common English/brands!
func init() {
	// Keep only truly non-English / non-brand pairs so we NEVER false-flag brands like
	// "bosch", "samsung", "xiaomi", "iphone", "lenovo", "makita", "intel", "ryzen", "nvidia",
	// "dyson", "philips", "braun", "karcher", "garmin", "logitech", "kingston", "sandisk",
	// "seagate", "gigabyte", "volkswagen", "hyundai", "nintendo", "playstation", "whatsapp",
	// "world", "python", "docker", "github", "windows", "linux", "android", "chrome", "yandex".
	keepAllowedInEN := []string{
		"wh", "wr", "th", "ch", "sh", "ph", "gh", "rh", "zh",
		"rg", "rk", "rl", "rm", "rn", "rp", "rc", "rb", "rf", "rw",
		"lt", "lk", "lm", "lp", "lb", "lc", "lf", "lg", "ln", "lr", "lw",
		"kt", "kr", "km", "kp", "kd", "dk",
		"nt", "nk", "nf", "nh", "nl", "nm", "np", "nr", "nw",
		"nd", "ng", "ns", "nc", "nx", "nz",
		"ms", "md", "mf", "mg", "mh", "mk", "ml", "mn", "mr", "mt", "mw", "mp", "mb",
		"gt", "gd", "dg", "gp", "pg", "gw", "gc", "cg",
		"hd", "hm", "hn", "hr", "ht", "hw", "hl", "hb", "hc", "hf", "hp",
		"tc", "tl", "tm", "tn", "td", "tf", "tb", "tp", "tk",
		"sb", "sd", "sf", "sg", "sr", "sv", "sm", "sn", "sl", "sp", "st", "sk", "sw",
		"wd", "wl", "wn", "wp", "wt", "wb", "wc", "wf", "wk", "wm",
		"yb", "yc", "yd", "yf", "yg", "yh", "yk", "yl", "ym", "yn", "yp", "yr", "ys", "yt", "yv", "yw",
		"pb", "pc", "pd", "pf", "pk", "pm", "pn", "pw",
		"fb", "bf", "fk", "kf", "fm", "fn", "fp", "fw",
		"bn", "nb", "bm", "bg", "gb", "bk", "kb", "bp",
		"vl", "vn", "vm", "vr", "vs", "vt", "vk", "kv", "vd", "vg",
		"lz", "mz", "nz", "pz", "rz", "tz", "wz", "gz", "zg", "hz", "kz", "zk", "fz", "zf",
		"dj", "jd", "bj", "sj", "rj", "nj", "lj", "mj",
		"nx", "tx", "px", "rx", "sx", "lx", "mx", "cx", "dx", "bx", "fx", "gx", "hx", "kx", "wx",
	}
	for _, bg := range keepAllowedInEN {
		delete(impossibleEnglishBigrams, bg)
	}
	// Explicitly retain the sharpest QWERTY-Russian-only pairs (j=о, q=й, f=а, v=м, x=ч, z=я)
	for _, bg := range []string{
		"gj", "vj", "fj", "kj", "hj", "tj", "cj", "pj", "qj", "wj", "xj", "yj", "zj",
		"jg", "jv", "jf", "jk", "jl", "jn", "jh", "jr", "jt", "jb", "jc", "jm", "jp", "jq", "js", "jw", "jx", "jy", "jz",
		"fq", "gq", "hq", "kq", "lq", "mq", "nq", "pq", "rq", "tq", "vq", "wq", "xq", "yq", "zq",
		"qf", "qg", "qh", "qk", "ql", "qm", "qn", "qp", "qr", "qt", "qv", "qw", "qx", "qy", "qz",
		"vf", "fv", "vb", "bv", "vh", "hv", "vp", "vw", "vx", "vz", "zv",
		"xb", "zx", "xz",
	} {
		impossibleEnglishBigrams[bg] = struct{}{}
	}
}

func makeWordSet(raw string) map[string]struct{} {
	fields := strings.Fields(raw)
	out := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		out[f] = struct{}{}
	}
	return out
}

// shortAmbiguousENToRU maps 1-2 letter QWERTY tokens to Russian prepositions/particles/pronouns
// used only when neighboring tokens in the same phrase already triggered EN->RU conversion.
var shortAmbiguousENToRU = makeWordSet(`
	d c r b z e j f
	yf yt lf gj pf jn bp nj jy vs ds ns yj bt dj cj
	rj j, lj gt dt rf nf nt ne bv b[ t. tq tt df
`)

// commonRussianLayoutWords is a compact built-in list of the most frequent Russian words
// so layout fixing works with >98% accuracy even before loading an external dictionary.
var commonRussianLayoutWords = makeWordSet(`
	привет мир как дела что это где когда почему зачем сколько можно нужно надо есть
	нет да или если потому поэтому очень хорошо плохо спасибо пожалуйста извините здравствуйте
	добрый день вечер утро ночь сегодня завтра вчера сейчас потом всегда никогда здесь там
	тут куда откуда кто кого кому кем чем меня тебя его ее нас вас их мне тебе ему ей нам вам им
	мой твой наш ваш свой этот эта эти тот весь все вся всех сам сама сами каждый другой
	купить цена цены рублей доставка москва россия спб питер казань новосибирск екатеринбург город
	улица дом квартира работа время жизнь человек люди год года лет месяц неделя час минута
	телефон смартфон ноутбук компьютер планшет телевизор наушники часы холодильник пылесос стиральная машина
	книга фильм музыка игра игры погода новости поиск сайт почта пароль логин вход выход
	скачать бесплатно онлайн смотреть читать слушать отзывы фото видео картинки карта маршрут переводчик
	магазин каталог товары скидки акции заказ корзина оплата кредит гарантия ремонт сервис поддержка
	вопрос ответ помощь проблема ошибка решение программа приложение система сервер данные файл
	текст слово слова язык русский английский люблю хочу могу знаю думаю вижу слышу
	пошел пришел сделал сказал написал найти сделать сказать писать работать жить быть стать дать
	взять понять видеть знать хотеть мочь идти хлеб вода кофе чай молоко мясо рыба сыр
	собака кошка кот друг семья мама папа белый белая черный красный синий зеленый новый новая
	старый большой маленький лучший красивый красивую быстрый простой нужный важный главный
	съесть объявление подъезд объект субъект юрист юг елка ежик еще уже только просто даже тоже
	также пока через после перед между около вокруг вместе рядом быстро много мало больше меньше
	лучше хуже совсем почти вроде типа конечно наверное возможно точно прямо сразу снова опять
	теперь тогда сюда туда домой дома улице городе стране мире стоит
	банк экран набор обувь мебель небо песню меню решаю
	кто-то из-за по-русски по-любому
`)

// protectedLatinWords protects frequent English words, tech terms, and global brands
// from accidental EN->RU layout conversion even with an empty user whitelist.
var protectedLatinWords = makeWordSet(`
	the and for are but not you all can had her was one our out day get has him his how man new now
	old see two way who boy did its let put say she too use with that this from they will have more
	when some time very what your just like into year good best free fast help home page work play
	game shop sale mini plus lite auto life love star gold blue dark pink gray grey black white green
	smart super ultra turbo power sport style music video photo audio world hello info news blog post
	book food coffee pizza water milk city line name text word link open file data code test user mail
	copy edit view list item size pack kids baby care skin hair body face hand foot soft hard cool warm
	cold high full real true safe pure zero pro max air top buy web app api yes fix run set add del end
	red car box bag cup key map art sun sea sky cat dog fit eco bio spa vip led lcd usb ssd hdd ram cpu
	gpu rgb nfc gps sim lte vpn dns ssh ssl tls tcp udp sql csv tsv xml pdf png jpg svg mp3 mp4 zip tar
	cli sdk ide orm jwt url uri seo ppc crm erp cms saas wasm json yaml html http https wifi linux macos
	unix bash curl wget make brew yarn pnpm
	nbsp mdash ndash laquo raquo quot hellip thinsp tctl ctrl nvme grpc smtp imap
	xlsx docx pptx webp avif flac mpeg pcie sata hdmi bios uefi acpi gpio uart mqtt simd
	llvm musl venv ruff mypy vite scss sass cors csrf oidc saml ldap rbac mtls quic icmp
	vlan dhcp cidr fqdn dkim ddos
	python golang rust java kotlin swift ruby perl scala dart react vue astro next nuxt node deno bun
	docker nginx redis kafka mongo mysql postgres sqlite clickhouse github gitlab bitbucket jira figma
	slack telegram whatsapp youtube tiktok twitch discord google yandex apple microsoft windows android
	chrome firefox safari opera edge openai chatgpt claude gemini llama pytorch onnx
	xiaomi redmi poco iphone ipad imac macbook airpods samsung galaxy huawei honor realme oppo vivo
	oneplus nothing motorola nokia sony playstation xbox nintendo steam asus acer lenovo thinkpad dell
	msi gigabyte intel amd ryzen nvidia geforce radeon kingston sandisk seagate toshiba transcend crucial
	logitech razer corsair hyperx steelseries anker ugreen baseus jbl bose marshall sennheiser garmin
	canon nikon fujifilm gopro dji bosch siemens philips braun tefal moulinex rowenta krups delonghi
	dyson karcher electrolux whirlpool indesit ariston beko haier midea hisense candy zanussi gorenje
	liebherr miele makita dewalt metabo hilti stihl husqvarna nike adidas reebok puma asics salomon
	columbia converse vans crocs fila kappa lacoste levis zara mango uniqlo ikea lego chanel dior gucci
	prada versace armani loreal nivea dove garnier vichy cerave toyota honda nissan mazda subaru suzuki
	mitsubishi lexus infiniti hyundai kia genesis bmw audi mercedes porsche volkswagen skoda volvo ford
	chevrolet jeep dodge tesla renault peugeot citroen opel fiat lada haval geely chery changan exeed
	omoda madrid london paris berlin tokyo dubai moscow russia rulemma ruspell rufuzzy
`)

// commonRussianBigrams contains the most frequent 2-letter Russian combinations.
var commonRussianBigrams = makeWordSet(`
	ст но то на ен ов ни ра во ко ро ан не ре ос пр по ал ор та те ер ин ет от ол ел ит он ка
	ть ак ри ес ис ли го ом ат ва ил де ны од ле ла ве ви об ск ло ар до ие ем ам ей ти да за
	ив ми ой ки тр ме пе че ма со ся мо ас их им ых ии па вы бо кр се си ди ру ик аз из ад ав
	вс сл ез ча ая ое ые ий ый му ну ку ту пу су бу ду гу лу ву чу жу шу щу ху зу цу
	бр вр гр др зр мр ср фр хр пл бл вл гл дл зл кл мл фл хл св зв тв дв кв гв хв шв
	сп см сн сх сч сш зд зб зг зн зм пт кт нт рт лт мт шт чт фт нд рд лд мд гд вд
	нк рк лк мк вк дк тк чк шк жк нн сс лл мм пп тт рр кк
	жа же жи жо ша ше ши шо ща ще щи що чи чо ца це ци цо цы ха хе хи хо фа фе фи фо
	ба бе би бы га ге ги гы дя ня ля ря тя мя вя пя бя зя кя ея ия оя уя ья ъя
	лю рю ню тю дю бю пю вю сю зю мю аю ею ию ою ую ью ъю юр юг
	эт эк эл эм эн эп эр эс эф эв яв яз як ял ям ян яр яс ят
	ль нь рь сь дь зь мь вь бь пь чь шь жь щь ье ьи ьо ьн ьс ьк ьш ьм ьт ьв ьд ьг ьз ьп ьб ьр
	ъе съ вз вн вп вт вх аг аж ай ап ах ач аш ащ ац еб ев ег ед еж ек еп ех еч еш ещ ец
	иб иг ид иж ип ир ич иш ищ иц ог ож оз ок оп ох оч ош ощ оц уб ув уг уд уж уз уй ук ул ум
	ун уп ур ус ут ух уч уш ущ уц ыб ыв ыг ыд ыж ыз ык ыл ым ын ып ыр ыс ыт ыч ыш ыц
	йс йн йт йк йд йм йв йл йп йр гн жн шн чн щн цн хн фн мн дн тн вн бн пн кн лн рн
	жж дд бб гг зз фф вв ее оо аа уу еф оф аф иф уф гм дм тм км рм лм вм хм шм чм жм цм
`)

// commonEnglishBigrams contains high-frequency 2-letter English/Latin pairs.
var commonEnglishBigrams = makeWordSet(`
	th he in er an re on at en nd ti es or te of ed is it al ar st to nt ng se ha as ou io le
	ve co me de hi ri ro ic ne ea ra ce li ch ll be ma si om ur ca el ta la ns di fo ho pe ec
	pr no ct us ac ot il tr ly nc et ut ss so rs un lo wa ge ie wh ee wi em ad ol rt po we na
	ul ni ts mo ow pa im mi ai sh ir su id os iv ia am fi ci vi pl ig tu ev ld ry mp fe bl ab
	gh ty op wo sa ay ex ke fr oo av ag if ap gr od bo sp rd do uc bu ei ov by rm ep tt oc fa
	ef cu rn sc gi da yo cr cl du ga qu ue ui ph ck nk sk pp mm nn rr dd gg bb ff zz cc
	xi ao ki ko ku ka yu ya za ze zi zo zu ba bi br dr fl gl sl sm sn sw tw wr kn pt xt
	ok ak ik uk ek ax ix ox ux dy sy py my ny cy gy hy ky
`)
