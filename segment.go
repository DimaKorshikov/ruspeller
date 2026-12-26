package ruspell

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// splitParticlesRight are Russian colloquial enclitic particles frequently glued to
// preceding pronouns/conjunctions ("еслиб" -> "если б", "ктож" -> "кто ж", "этож" -> "это ж").
var splitParticleBaseWords = map[string]struct{}{
	"если": {}, "кто": {}, "что": {}, "ты": {}, "вы": {}, "мы": {}, "он": {}, "она": {},
	"они": {}, "это": {}, "вот": {}, "так": {}, "как": {}, "где": {}, "куда": {},
	"когда": {}, "хотя": {}, "хоть": {}, "то": {}, "же": {}, "тут": {}, "там": {},
}

// suggestHyphenInsertion checks whether an OOV Cyrillic word is a missing-hyphen version
// of a canonical hyphenated Russian form present in the verified dictionary
// (e.g. "ктото" -> "кто-то", "изза" -> "из-за", "полюбому" -> "по-любому").
func (m *unigramModel) suggestHyphenInsertion(q string) (Candidate, bool) {
	if m == nil {
		return Candidate{}, false
	}
	rs := []rune(q)
	n := len(rs)
	if n < 4 || n > 36 {
		return Candidate{}, false
	}

	var best Candidate
	hasBest := false

	for k := 2; k <= n-2; k++ {
		left := string(rs[:k])
		right := string(rs[k:])

		validBoundary := false
		switch right {
		case "то", "либо", "нибудь", "таки":
			validBoundary = true
		}
		if !validBoundary {
			switch left {
			case "из", "по", "кое":
				validBoundary = true
			}
		}
		if !validBoundary && k >= 4 && (n-k) >= 4 && !isSolidRussianCompoundPrefix(left) {
			validBoundary = true
		}
		if !validBoundary {
			continue
		}

		cand := left + "-" + right
		if !m.isValid(cand) {
			continue
		}

		// Prefer canonical particle/preposition hyphenations slightly higher than long compounds
		score := 5.6
		if right == "то" || right == "либо" || right == "нибудь" || right == "таки" || left == "из" || left == "по" || left == "кое" {
			score = 6.2
		}
		c := Candidate{
			Word:  cand,
			Cost:  0.35,
			Score: score,
			Freq:  500,
		}
		if !hasBest || c.Score > best.Score || (c.Score == best.Score && c.Word < best.Word) {
			best = c
			hasBest = true
		}
	}
	return best, hasBest
}

// splitCandidate holds a scored 1->2 segmentation hypothesis for an OOV word.
type splitCandidate struct {
	w1        string
	w2        string
	combined  string
	score     float64
	bigramCnt uint32
	hasBigram bool
	cost      float64
}

// suggestSplit evaluates 1->2 word splits for an OOV Cyrillic word (e.g. "купитьтелефон" ->
// "купить телефон", "незнаю" -> "не знаю", "вобщем"/"вообщем" -> "в общем", "потомучто" -> "потому что").
// Always compares against conservative thresholds so valid compounds and unknown proper names are not broken.
func (m *unigramModel) suggestSplit(q, prevCtx, nextCtx string, opts Options) (splitCandidate, bool) {
	if m == nil || m.words == nil {
		return splitCandidate{}, false
	}
	rs := []rune(q)
	n := len(rs)
	if n < 3 || n > 48 {
		return splitCandidate{}, false
	}

	var best splitCandidate
	hasBest := false

	consider := func(sc splitCandidate) {
		if !hasBest || sc.score > best.score || (sc.score == best.score && sc.combined < best.combined) {
			best = sc
			hasBest = true
		}
	}

	// Special Russian preposition vocalization confusion: "во" + vowel-initial word ("вообщем" -> "в общем")
	// Only fires when ("в", rest) is a high-frequency written-Russian bigram and ("во", rest) is not.
	if m.bigrams != nil && n >= 6 && rs[0] == 'в' && rs[1] == 'о' && rs[2] == 'о' {
		rest := string(rs[2:])
		if bf := m.bigrams.freq("в", rest); bf >= 500 && m.bigrams.freq("во", rest) == 0 {
			_, f2, _ := m.words.lookup(rest)
			if f2 >= 100 {
				extBonus := 0.0
				if prevCtx != "" && m.bigrams.freq(prevCtx, "в") > 0 {
					extBonus += 0.3
				}
				if nextCtx != "" && m.bigrams.freq(rest, nextCtx) > 0 {
					extBonus += 0.5
				}
				score := 1.45*math.Log10(float64(bf)+1.0) + 0.25*math.Log10(float64(f2)+1.0) + extBonus
				consider(splitCandidate{
					w1:        "в",
					w2:        rest,
					combined:  "в " + rest,
					score:     math.Round(score*1000) / 1000,
					bigramCnt: bf,
					hasBigram: true,
					cost:      0.50,
				})
			}
		}
	}

	minSingleLeftBF := uint32(200)
	minBigramPairBF := uint32(35)
	minNoBigramFreq := uint32(300)
	if opts.Profile == ProfileBalanced {
		minSingleLeftBF = 80
		minBigramPairBF = 15
		minNoBigramFreq = 120
	}

	for k := 1; k < n; k++ {
		w1 := string(rs[:k])
		w2 := string(rs[k:])
		r1Len := k
		r2Len := n - k

		// Validate left piece
		var f1 uint32
		leftSingle := r1Len == 1
		if leftSingle {
			if !isSingleLetterRUFunctionWord(w1) || r2Len < 3 {
				continue
			}
			f1 = uint32(m.unigramPriorFreq(w1))
		} else {
			if id, f, ok := m.words.lookup(w1); ok && id != 0 && f > 0 {
				f1 = f
			} else if r1Len >= 5 && r2Len >= 4 && m.isValid(w1) {
				f1 = 15 // verified rare inflected form in long glued pair (e.g. "профессиональнаякарьера")
			} else {
				continue
			}
		}

		// Validate right piece
		var f2 uint32
		rightSingle := r2Len == 1
		if rightSingle {
			if isSingleLetterRUSplitParticle(w2) {
				if _, ok := splitParticleBaseWords[w1]; !ok {
					continue
				}
				// Colloquial enclitic particles "б"/"ж" ("еслиб"->"если б", "ктож"->"кто ж", "этож"->"это ж")
				if n >= 3 {
					score := 3.6 + 0.25*math.Log10(float64(f1)+1.0)
					consider(splitCandidate{
						w1:        w1,
						w2:        w2,
						combined:  w1 + " " + w2,
						score:     math.Round(score*1000) / 1000,
						hasBigram: false,
						cost:      0.55,
					})
				}
				continue
			}
			// Trailing single-letter conjunction "и" glued to a long word ("иностранныхи" -> "иностранных и")
			if w2 == "и" && r1Len >= 5 && m.bigrams != nil && nextCtx != "" {
				bf := m.bigrams.freq(w1, "и")
				rf := m.bigrams.freq("и", nextCtx)
				if bf >= 50 && rf >= 50 {
					score := 1.1*math.Log10(float64(bf)+1.0) + 0.5*math.Log10(float64(rf)+1.0)
					consider(splitCandidate{
						w1:        w1,
						w2:        w2,
						combined:  w1 + " " + w2,
						score:     math.Round(score*1000) / 1000,
						bigramCnt: bf,
						hasBigram: true,
						cost:      0.65,
					})
				}
			}
			continue
		} else {
			if id, f, ok := m.words.lookup(w2); ok && id != 0 && f > 0 {
				f2 = f
			} else if r2Len >= 5 && r1Len >= 4 && m.isValid(w2) {
				f2 = 15
			} else {
				continue
			}
		}

		// Score (w1, w2) pair using bigram evidence or strict long-word joint threshold
		var bf uint32
		if m.bigrams != nil {
			bf = m.bigrams.freq(w1, w2)
		}

		var extBonus float64
		if m.bigrams != nil && !opts.DisableBigrams && !opts.ByWords {
			if prevCtx != "" {
				if lbf := m.bigrams.freq(prevCtx, w1); lbf > 0 {
					extBonus += 0.25 * math.Log10(float64(lbf)+1.0)
				}
			}
			if nextCtx != "" {
				if rbf := m.bigrams.freq(w2, nextCtx); rbf > 0 {
					extBonus += 0.25 * math.Log10(float64(rbf)+1.0)
				}
			}
		}

		if leftSingle {
			// Single-letter preposition/conjunction on left ("в общем", "в смысле", "в связи", "и так"):
			// MUST have strong bigram evidence AND valid frequent right word!
			if bf < minSingleLeftBF || f2 < 50 {
				continue
			}
			// Guard against splitting rare OOV nouns starting with "о"/"у"/"а"/"я" unless bigram is very strong
			if w1 != "в" && w1 != "с" && w1 != "и" && w1 != "к" && bf < minSingleLeftBF*3 {
				continue
			}
			score := 1.45*math.Log10(float64(bf)+1.0) + 0.25*math.Log10(float64(f2)+1.0) + extBonus
			consider(splitCandidate{
				w1:        w1,
				w2:        w2,
				combined:  w1 + " " + w2,
				score:     math.Round(score*1000) / 1000,
				bigramCnt: bf,
				hasBigram: true,
				cost:      0.50,
			})
			continue
		}

		// Productive bound compound component ("инвест-" is never a standalone Russian word in
		// normal prose; a noisy bigram like "инвест стандарту" must not split a solid compound).
		if w1 == "инвест" {
			continue
		}

		// Both parts have >= 2 runes
		if bf >= minBigramPairBF || (bf > 0 && r1Len >= 4 && r2Len >= 4) {
			if f1 < 25 || f2 < 25 {
				continue
			}
			// Guard against splitting short 4..5 rune OOV typos into two tiny 2-rune words unless bigram is huge
			if r1Len == 2 && r2Len == 2 && bf < 500 {
				continue
			}
			score := 1.35*math.Log10(float64(bf)+1.0) + 0.30*(math.Log10(float64(f1)+1.0)+math.Log10(float64(f2)+1.0)) + extBonus
			consider(splitCandidate{
				w1:        w1,
				w2:        w2,
				combined:  w1 + " " + w2,
				score:     math.Round(score*1000) / 1000,
				bigramCnt: bf,
				hasBigram: true,
				cost:      0.55,
			})
			continue
		}

		// No direct bigram in table (e.g. "купитьтелефон", "профессиональнаякарьера", "хорошаяпогода"):
		// Never split productive Russian compound prefixes ("автомойка", "самоочистка", "видеозвонок")
		// or short 2..3 rune prefixes ("не-", "по-", "на-", "под-", "про-", "при-") without bigram proof!
		if isRussianCompoundPrefix(w1) {
			continue
		}
		minF := f1
		if f2 < minF {
			minF = f2
		}
		maxF := f1
		if f2 > maxF {
			maxF = f2
		}
		longPair := r1Len >= 5 && r2Len >= 5 && minF >= minNoBigramFreq
		midLongPair := ((r1Len == 4 && r2Len >= 5) || (r1Len >= 5 && r2Len == 4)) && minF >= 1000 && maxF >= 2000
		veryLongPair := r1Len >= 6 && r2Len >= 6 && f1 >= 15 && f2 >= 15 && maxF >= 200
		gluedDlya := w1 == "для" && r2Len >= 5 && f2 >= 500
		if !longPair && !midLongPair && !veryLongPair && !gluedDlya {
			continue
		}

		score := 0.55*(math.Log10(float64(f1)+1.0)+math.Log10(float64(f2)+1.0)) - 1.15 + extBonus
		if score < 2.6 {
			continue
		}
		consider(splitCandidate{
			w1:        w1,
			w2:        w2,
			combined:  w1 + " " + w2,
			score:     math.Round(score*1000) / 1000,
			hasBigram: false,
			cost:      0.85,
		})
	}

	return best, hasBest
}

// mergeProposal describes a 2->1 or 3->1 token merge spanning tokens[i..i+spanTokens-1].
type mergeProposal struct {
	spanTokens int // 2 or 3
	corrected  string
	confidence float64
}

// isSolidRussianCompoundPrefix returns true for Russian prefixes/first stems of length >= 4
// whose compounds are normatively solid (PAS Lopatina §116-119, e.g. "полу-" in "полулитром",
// "аудиоинтервью", "автопроизводитель", "фоторобот"). Deliberately excludes hyphen-productive
// prefixes such as "мини", "интернет", "онлайн", "смарт", "дизель", "кофе", "машино", color stems,
// directional stems, and "мало".
func isSolidRussianCompoundPrefix(left string) bool {
	switch left {
	case "полу", "авто", "авиа", "аудио", "видео", "фото", "ультра", "супер", "гипер",
		"микро", "макро", "мега", "сверх", "само", "электро", "анти", "квази", "псевдо", "евро",
		"термо", "гидро", "аэро", "агро", "турбо", "нейро", "крипто", "кибер",
		"мото", "вело", "кино", "радио", "теле", "медиа", "тепло", "прямо", "инвест":
		return true
	}
	return false
}

// verifiedYoMergedWords lists verified common Russian words containing explicit 'ё' that may be
// produced when merging split fragments containing 'ё'/'Ё' (because model.words folds ё->е and
// cannot alone distinguish e.g. valid "ещё" from bogus "от слёживания" -> "отслеживания").
var verifiedYoMergedWords = map[string]struct{}{
	"ещё": {}, "всё": {}, "придёт": {}, "придётся": {}, "идёт": {},
	"найдёт": {}, "найдётся": {}, "пойдёт": {}, "пройдёт": {}, "уйдёт": {},
	"войдёт": {}, "дойдёт": {}, "отойдёт": {}, "подойдёт": {}, "перейдёт": {},
	"вернётся": {}, "начнётся": {}, "даёт": {}, "даётся": {},
	"берёт": {}, "берётся": {}, "ведёт": {}, "ведётся": {},
	"живёт": {}, "зовёт": {}, "несёт": {}, "везёт": {}, "ждёт": {},
	"поёт": {}, "пьёт": {}, "бьёт": {}, "льёт": {}, "шьёт": {},
	"вперёд": {}, "наперёд": {}, "вдвоём": {}, "втроём": {},
	"причём": {}, "нипочём": {}, "почём": {},
	"зачёт": {}, "расчёт": {}, "учёт": {},
	"полёт": {}, "самолёт": {}, "вертолёт": {},
	"приём": {}, "подъём": {}, "объём": {}, "разъём": {},
	"своём": {}, "твоём": {}, "моём": {},
}

func isSpaceHTMLEntity(s string) bool {
	return strings.EqualFold(s, "&nbsp;") || strings.EqualFold(s, "&#160;") || strings.EqualFold(s, "&#xa0;")
}

func hasCleanMergeLeftBoundary(text string, tokens []token, idx int) bool {
	start := tokens[idx].ByteStart
	if start <= 0 {
		return true
	}
	if idx > 0 && tokens[idx-1].Kind == tokTag && tokens[idx-1].ByteEnd == start {
		tag := tokens[idx-1].Text
		return (len(tag) > 0 && tag[0] == '<') || isSpaceHTMLEntity(tag)
	}
	prevR, _ := utf8.DecodeLastRuneInString(text[:start])
	if unicode.IsSpace(prevR) {
		return true
	}
	switch prevR {
	case '(', '[', '{', '«', '„', '“', '"', '\'', '‘', '‚', '—', '–', '•',
		',', ';', ':', '!', '?', '…':
		return true
	}
	return false
}

func hasCleanMergeRightBoundary(text string, tokens []token, idx int) bool {
	end := tokens[idx].ByteEnd
	if end >= len(text) {
		return true
	}
	if idx+1 < len(tokens) && tokens[idx+1].Kind == tokTag && tokens[idx+1].ByteStart == end {
		tag := tokens[idx+1].Text
		return (len(tag) > 0 && tag[0] == '<') || isSpaceHTMLEntity(tag)
	}
	nextR, _ := utf8.DecodeRuneInString(text[end:])
	if unicode.IsSpace(nextR) {
		return true
	}
	switch nextR {
	case '.', ',', ';', ':', '!', '?', '…', ')', ']', '}', '»', '”', '“', '"', '\'', '’', '‚', '—', '–':
		return true
	}
	return false
}

func mergeHasExplicitYo(parts ...string) bool {
	for _, p := range parts {
		if strings.ContainsAny(p, "ёЁ") {
			return true
		}
	}
	return false
}

func restoreMergedYo(merged string, parts ...string) (string, bool) {
	mr := []rune(merged)
	idx := 0
	for _, p := range parts {
		for _, r := range p {
			if idx >= len(mr) {
				return "", false
			}
			if (r == 'ё' || r == 'Ё') && mr[idx] == 'е' {
				mr[idx] = 'ё'
			}
			idx++
		}
	}
	if idx != len(mr) {
		return "", false
	}
	return string(mr), true
}

func styleMergedResult(base string, parts ...string) string {
	letters := 0
	allUpper := true
	for _, p := range parts {
		for _, r := range p {
			if unicode.IsLetter(r) {
				letters++
				if !unicode.IsUpper(r) {
					allUpper = false
				}
			}
		}
	}
	if letters >= 2 && allUpper {
		return strings.ToUpper(base)
	}
	return preserveCase(parts[0], base)
}

func formatVerifiedDirectMerge(merged string, parts ...string) (string, bool) {
	base := merged
	if mergeHasExplicitYo(parts...) {
		yoForm, ok := restoreMergedYo(merged, parts...)
		if !ok {
			return "", false
		}
		if _, verified := verifiedYoMergedWords[yoForm]; !verified {
			return "", false
		}
		base = yoForm
	}
	return styleMergedResult(base, parts...), true
}

// isPlainSpaceBetween returns true iff the text between tokens[a] and tokens[b] is strictly
// ASCII spaces (no punctuation, newlines, or tabs), keeping merges strictly inside one phrase.
func isPlainSpaceBetween(text string, a, b token) bool {
	if b.ByteStart <= a.ByteEnd || b.ByteStart > len(text) {
		return false
	}
	gap := text[a.ByteEnd:b.ByteStart]
	for i := 0; i < len(gap); i++ {
		if gap[i] != ' ' {
			return false
		}
	}
	return len(gap) > 0
}

// tryMergeTokens evaluates safe 3->1 and 2->1 merges starting at token index i:
//   - 3->1 split fragments ("в ме сте" -> "вместе") when >= 2 fragments are OOV
//   - 2->1 bound hyphen particles ("кого нибудь" -> "кого-нибудь", "из под" -> "из-под", "из за" -> "из-за")
//   - 2->1 broken word fragments ("време ни" -> "времени", "пожалуй ста" -> "пожалуйста", "из вне" -> "извне")
//   - 2->1 high-confidence bigram-supported merges ("по тому что" -> "потому что") while preserving
//     contrastive phrases ("по тому пути", "в том месте", "что бы ни случилось", "то же самое").
func (e *Engine) tryMergeTokens(
	model *unigramModel,
	tokens []token,
	i int,
	text string,
	prevCtx string,
	opts Options,
	textHasLower bool,
	atSentenceStart bool,
) (mergeProposal, bool) {
	if model == nil || model.words == nil || i+1 >= len(tokens) {
		return mergeProposal{}, false
	}
	t0, t1 := tokens[i], tokens[i+1]
	if !hasCleanMergeLeftBoundary(text, tokens, i) {
		return mergeProposal{}, false
	}
	if !isPlainSpaceBetween(text, t0, t1) {
		return mergeProposal{}, false
	}
	if !isMergeEligibleToken(e, model, t0, opts, textHasLower, atSentenceStart) ||
		!isMergeEligibleToken(e, model, t1, opts, textHasLower, false) {
		return mergeProposal{}, false
	}

	w0 := normalizeKey(t0.Text)
	w1 := normalizeKey(t1.Text)
	if strings.ContainsRune(w0, '-') || strings.ContainsRune(w1, '-') {
		return mergeProposal{}, false
	}

	// 1. 3->1 severely fragmented word ("в ме сте" -> "вместе"):
	// Requires >= 2 OOV fragments and a high-frequency merged unigram.
	if i+2 < len(tokens) && isPlainSpaceBetween(text, t1, tokens[i+2]) && hasCleanMergeRightBoundary(text, tokens, i+2) {
		t2 := tokens[i+2]
		if isMergeEligibleToken(e, model, t2, opts, textHasLower, false) {
			w2 := normalizeKey(t2.Text)
			if !strings.ContainsRune(w2, '-') {
				oovCnt := 0
				if !model.isValidOrSingleRU(w0) {
					oovCnt++
				}
				if !model.isValidOrSingleRU(w1) {
					oovCnt++
				}
				if !model.isValidOrSingleRU(w2) {
					oovCnt++
				}
				if oovCnt >= 2 {
					merged3 := w0 + w1 + w2
					if id, f, ok := model.words.lookup(merged3); ok && id != 0 && f >= 200 {
						if styled, ok := formatVerifiedDirectMerge(merged3, t0.Text, t1.Text, t2.Text); ok {
							return mergeProposal{
								spanTokens: 3,
								corrected:  styled,
								confidence: 0.94,
							}, true
						}
					}
				}
			}
		}
	}

	if !hasCleanMergeRightBoundary(text, tokens, i+1) {
		return mergeProposal{}, false
	}

	// Compute right context after t1 (if separated by plain space without punctuation)
	nextCtx := ""
	if i+2 < len(tokens) && isPlainSpaceBetween(text, t1, tokens[i+2]) {
		nextCtx = normalizeContextToken(tokens[i+2].Text)
	}

	// 2. Bound Russian hyphen particles & complex prepositions ("кого нибудь" -> "кого-нибудь",
	// "из под" -> "из-под", "из за" -> "из-за").
	// Note: "либо" is intentionally NOT merged from space-separated words because Russian uses the
	// legitimate correlative conjunction "что либо X, либо Y" ("Я понял, что либо ты, либо я ошибаюсь").
	if w1 == "нибудь" {
		cand := w0 + "-" + w1
		if model.isValid(cand) {
			leftBase := w0
			if mergeHasExplicitYo(t0.Text) {
				if restored, ok := restoreMergedYo(w0, t0.Text); ok {
					leftBase = restored
				}
			}
			return mergeProposal{
				spanTokens: 2,
				corrected:  styleMergedResult(leftBase+"-"+w1, t0.Text, t1.Text),
				confidence: 0.96,
			}, true
		}
	}
	if w0 == "из" && (w1 == "под" || w1 == "за") {
		cand := w0 + "-" + w1
		if model.isValid(cand) {
			return mergeProposal{
				spanTokens: 2,
				corrected:  styleMergedResult(cand, t0.Text, t1.Text),
				confidence: 0.95,
			}, true
		}
	}

	// 3. Direct 2->1 merge (w0 + w1 -> merged):
	merged := w0 + w1
	id, mFreq, ok := model.words.lookup(merged)
	if !ok || id == 0 || mFreq < 30 {
		return mergeProposal{}, false
	}

	v0 := model.isValidOrSingleRU(w0)
	v1 := model.isValidOrSingleRU(w1)

	// 3a. At least one fragment is OOV ("време ни" -> "времени", "полу слова" -> "полуслова")
	if !v0 || !v1 {
		// Direct 2->1 merge guard: never glue a valid Russian word onto a trailing single-letter
		// OOV token. Protects abbreviations ("по п. 2", "до н. э.", "но т.к.", "Ну т.е.",
		// "на м. Сокольники", "по д. 12"), sizes/units ("на м", "размер м и л", "больше м"),
		// uppercase designations ("до М", "за Л"), and colloquial particles ("что б", "но ж", "у ж").
		// Genuine split words like "жизн ь" -> "жизнь" or "приве т" -> "привет" have !v0, and
		// 3->1 severely fragmented splits ("в ме сте" -> "вместе", "до л г" -> "долг") run in step 1.
		if v0 && !v1 && t1.RuneLen == 1 {
			return mergeProposal{}, false
		}
		// Never glue a single uppercase Cyrillic designation letter onto an already-valid
		// Russian word ("Б или", "ТИПА Б ИЛИ").
		// Genuine sentence-start splits ("П ривет", "С пасибо") have an OOV right fragment !v1.
		if isSingleUpperLetter(t0.Text) && !v0 && v1 {
			return mergeProposal{}, false
		}
		// Never glue an OOV typo onto a following single-letter Russian preposition/conjunction
		// (e.g. "с рисунко в альбоме" must fix "рисунко"->"рисунком", NOT merge "рисунко в"->"рисунков").
		if !v0 && isSingleLetterRUFunctionWord(w1) {
			return mergeProposal{}, false
		}
		// Guard: if the OOV fragment alone has a very close 1-word typo with high frequency
		// AND there is a bigram with the neighbor, prefer 1-word typo over merge.
		if !v0 && v1 {
			if cands, _, _ := model.suggestTypoWithContext(t0.Text, prevCtx, w1, opts); len(cands) > 0 && cands[0].Cost <= 0.60 {
				if model.bigrams != nil && model.bigrams.freq(cands[0].Word, w1) > 0 {
					return mergeProposal{}, false
				}
			}
		}
		if v0 && !v1 {
			if cands, _, _ := model.suggestTypoWithContext(t1.Text, w0, nextCtx, opts); len(cands) > 0 && cands[0].Cost <= 0.60 {
				if model.bigrams != nil && model.bigrams.freq(w0, cands[0].Word) > 0 {
					return mergeProposal{}, false
				}
			}
		}
		styled, ok := formatVerifiedDirectMerge(merged, t0.Text, t1.Text)
		if !ok {
			return mergeProposal{}, false
		}
		return mergeProposal{
			spanTokens: 2,
			corrected:  styled,
			confidence: 0.92,
		}, true
	}

	// 3b. Both fragments are valid words: require strong bigram / zero-collocation proof
	// so legitimate phrases ("по тому пути", "в том месте", "что бы ни случилось", "то же самое",
	// "за тем столом") are NEVER merged!
	if model.bigrams == nil || opts.DisableBigrams {
		return mergeProposal{}, false
	}

	// Specific high-confidence contextual merge: "по тому что" -> "потому что"
	if w0 == "по" && w1 == "тому" && nextCtx == "что" {
		if model.bigrams.freq("потому", "что") >= 5000 {
			return mergeProposal{
				spanTokens: 2,
				corrected:  preserveCase(t0.Text, "потому"),
				confidence: 0.94,
			}, true
		}
	}

	// Unambiguous split words where the two halves NEVER collocate in written Russian (bigram == 0)
	// and the first half is a canonical bound Russian prefix/particle ("ни кого" -> "никого",
	// "пол часа" -> "полчаса", "до нельзя" -> "донельзя", "из вне" -> "извне").
	if mFreq >= 500 && model.bigrams.freq(w0, w1) == 0 && isCanonicalMergeLeft(w0, w1) {
		styled, ok := formatVerifiedDirectMerge(merged, t0.Text, t1.Text)
		if !ok {
			return mergeProposal{}, false
		}
		return mergeProposal{
			spanTokens: 2,
			corrected:  styled,
			confidence: 0.90,
		}, true
	}

	return mergeProposal{}, false
}

func isCanonicalMergeLeft(w0, w1 string) bool {
	if isSingleLetterRUFunctionWord(w1) {
		return false
	}
	switch w0 {
	case "пол":
		// "пол часа" -> "полчаса", "пол года" -> "полгода", "пол дня" -> "полдня", "пол пути" -> "полпути"
		return len([]rune(w1)) >= 3
	case "ни":
		switch w1 {
		case "кого", "кому", "кем", "ком", "чего", "чему", "чем", "куда", "когда", "откуда", "где", "как":
			return true
		}
	case "из":
		return w1 == "вне"
	case "до":
		return w1 == "нельзя"
	}
	return false
}

func (m *unigramModel) isValidOrSingleRU(norm string) bool {
	if isSingleLetterRUFunctionWord(norm) {
		return true
	}
	return m.isValid(norm)
}

func isMergeEligibleToken(e *Engine, model *unigramModel, tok token, opts Options, textHasLower, atSentenceStart bool) bool {
	if tok.Kind != tokWord || !isPureCyrillicWord(tok.Text) {
		return false
	}
	prot := e.isProtected(tok, opts, model)
	if prot != protectNone && prot != protectValidWord && prot != protectShort {
		return false
	}
	if hasMixedInternalCase(tok.Text) {
		return false
	}
	// Single uppercase Cyrillic designation letter mid-sentence (both t0 and t1/t2:
	// "типа Б или", "пункта Б или В", "размер от S до М", "выход в зал Б"): never merge!
	if textHasLower && !atSentenceStart && isSingleUpperLetter(tok.Text) {
		return false
	}
	if opts.Profile == ProfileSafe && !atSentenceStart && isTitleCaseWord(tok.Text) {
		return false
	}
	if opts.Profile == ProfileSafe && textHasLower && isAllUpperLetters(tok.Text) && tok.RuneLen <= 5 {
		return false
	}
	// Do not touch tokens covered by user overrides
	if !opts.DisableOverrides && e != nil && len(e.overrides) > 0 {
		if _, ok := e.overrides[normalizeKey(tok.Text)]; ok {
			return false
		}
	}
	return true
}

func isSingleUpperLetter(s string) bool {
	if s == "" {
		return false
	}
	r, sz := utf8.DecodeRuneInString(s)
	return sz == len(s) && unicode.IsUpper(r)
}

// isRussianCompoundPrefix reports productive Russian compound prefixoids ("авто-", "само-",
// "видео-", "электро-", "термо-", numeral stems "одно-/двух-/трех-/четырех-...", and -о/-е
// connecting-vowel stems like "масло-", "солнце-") that form solid compound nouns/adjectives
// ("автомойка", "двухместный", "маслостанция", "солнцезащита") and must never be split without
// strong bigram evidence.
func isRussianCompoundPrefix(w string) bool {
	switch w {
	case "авто", "само", "фото", "видео", "аудио", "электро", "мото", "вело", "кино",
		"радио", "теле", "мега", "мини", "микро", "макро", "супер", "гипер", "ультра", "сверх",
		"анти", "полу", "квази", "псевдо", "евро", "био", "эко", "гео", "термо", "гидро",
		"аэро", "авиа", "агро", "зоо", "турбо", "нейро", "крипто", "кибер", "нефте", "газо", "энерго",
		"металло", "стекло", "дерево", "тепло", "водо", "свето", "звуко", "цвето",
		"масло", "солнце", "воздухо", "бензо", "дизель", "паро", "пневмо", "вибро",
		"инфо", "моно", "поли", "мульти", "стерео", "орто", "ретро", "робо", "техно",
		"спец", "спорт", "строй", "пром", "гос", "рос", "инвест", "кофе",
		"хлебо", "мясо", "рыбо", "лесо", "судо", "машино", "приборо", "станко",
		"одно", "двух", "трех", "четырех", "пяти", "шести", "семи", "восьми", "девяти", "десяти", "сто", "тысяче",
		"много", "мало", "высоко", "низко", "широко", "глубоко", "быстро", "долго",
		"кратко", "ново", "старо", "крупно", "мелко", "тонко", "толсто", "остро",
		"сухо", "сыро", "черно", "бело", "красно", "сине", "зелено", "желто", "серо", "темно", "светло", "ярко",
		"прямо", "криво", "равно", "разно", "едино", "обще", "взаимо",
		"средне", "верхне", "нижне", "северо", "юго", "восточно", "западно", "полно", "чисто",
		"влаго", "ударо", "огне", "морозо", "жаро", "жиро", "грязе", "ветро", "взрыво", "пожаро",
		"износо", "пыле", "шумо",
		"интернет", "онлайн", "офлайн", "оффлайн", "медиа", "веб", "смарт":
		return true
	}
	return false
}
