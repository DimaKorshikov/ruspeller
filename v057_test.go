package ruspell

import (
	"bufio"
	"compress/gzip"
	"os"
	"strings"
	"sync"
	"testing"
)

var (
	v057ModelOnce sync.Once
	v057ModelEng  *Engine
	v057ModelErr  error
)

func loadV057Model(t *testing.T) *Engine {
	t.Helper()
	v057ModelOnce.Do(func() {
		v057ModelEng, v057ModelErr = Load("model")
	})
	if v057ModelErr != nil {
		t.Fatalf("Load(model): %v", v057ModelErr)
	}
	return v057ModelEng
}

// TestV057LayoutSKUGuardPass2AndSplit guards all three systemic Zero-Harm / layout improvements:
//  1. Numeric SKU/model-code guard for shortVowellessCollision ("ctk 496", "lfh 0327",
//     "hjr 3 ff s h", "купить lfh 0327", "496 ctk"): protects 3-char vowelless Latin model codes
//     adjacent to non-Cyrillic numeric/model tokens when no other independent strong EN->RU tokens
//     appear in the clause, while keeping punctuation-marked layout abbreviations ("fr, 32700" ->
//     "акб 32700", "l;b 20" -> "джи 20"), core layout words ("rfr 100" -> "как 100", "ljv 5" ->
//     "дом 5"), standalone "xtr" -> "чек", and strong EN->RU phrases ("regbnm xtr 500").
//  2. Dominant EN->RU clause Pass 2 promotion away from distant mistyped/Latin tokens
//     ("ndjhxtcrbt buhirb kz ltntq 9-10 ktn yf cfqnt" repairs "yf" -> "на") without leaking
//     into Latin-adjacent ambiguous tokens ("samsung d rfr nfr" keeps "d").
//  3. Post-layout 1->2 split & hyphenation refinement for OOV glued Russian words
//     ("gjltkrb bp lthtdf yf yjdsqujl vfkmxbre" -> "поделки из дерева на новый год мальчику",
//     "rnjnj" -> "кто-то", "regbnmntktajy" -> "купить телефон").
func TestV057LayoutSKUGuardPass2AndSplit(t *testing.T) {
	eng := loadV057Model(t)

	keepBothProfiles := []string{
		"ctk 496",
		"lfh 0327",
		"hjr 3 ff s h",
		"купить lfh 0327",
		"шланг радиатора lfh 0327 цена",
		"синтезатор ctk 496 обзор",
		"реле hjr 3 ff s h",
		"496 ctk",
		"ctk\u00a0496",
		"496\u00a0ctk",
		"ctk 496 lfh 0327",
		"casio ctk 496",
		"logitech mx keys s",
		"ось z и пункт b",
	}

	profiles := []Profile{ProfileSafe, ProfileBalanced}
	for _, prof := range profiles {
		for _, in := range keepBothProfiles {
			res := eng.CheckWithOptions(in, Options{Profile: prof})
			if res.Changed || res.Corrected != in {
				t.Errorf("profile=%v Check(%q) changed -> %q (%+v)", prof, in, res.Corrected, res.Corrections)
			}
		}
	}

	// FixLayout alone must also preserve numeric SKU/model codes (including NBSP and colon/semicolon boundaries)
	// and never invoke post-layout split/typo refinement.
	for _, tc := range []struct{ in, want string }{
		{"ctk 496", "ctk 496"},
		{"ctk\u00a0496", "ctk\u00a0496"},
		{"lfh 0327", "lfh 0327"},
		{"hjr 3 ff s h", "hjr 3 ff s h"},
		{"купить lfh 0327", "купить lfh 0327"},
		{"496 ctk: regbnm", "496 ctk: купить"},
		{"496 ctk : regbnm", "496 ctk : купить"},
		{"496 ctk; regbnm", "496 ctk; купить"},
		{"496 ctk ; regbnm", "496 ctk ; купить"},
		{"496 cnf: regbnm", "496 cnf: купить"},
		{"496 cnf; regbnm", "496 cnf; купить"},
		{"496 hfl: regbnm", "496 hfl: купить"},
		{"496 hfl; regbnm", "496 hfl; купить"},
		{"496 ctk… regbnm", "496 ctk… купить"},
		{"ctk 496… regbnm", "ctk 496… купить"},
		{"496 ctk;, regbnm", "496 ctk;, купить"},
		{"Canon 5 D, rfr regbnm", "Canon 5 D, как купить"},
		{"iphone 5 c rfr regbnm", "iphone 5 c как купить"},
		{"samsung z b rfr nfr", "samsung z b как так"},
		{"Casio ctk b, rfr regbnm", "Casio ctk b, как купить"},
		{"rfr regbnm b ctk Casio", "как купить b ctk Casio"},
		{"casio ctk c rfr regbnm", "casio ctk c как купить"},
		{"shimano xtr c, rfr regbnm", "shimano xtr c, как купить"},
		{"logitech keys c rfr regbnm", "logitech keys c как купить"},
		{"Casio fr, b rfr regbnm", "Casio fr, b как купить"},
		{"regbnmntktajy довери", "купитьтелефон довери"},
		{"gjltkrb bp lthtdf yf yjdsqujl vfkmxbre", "поделки из дерева на новыйгод мальчику"},
	} {
		if got := eng.FixLayout(tc.in); got != tc.want {
			t.Errorf("FixLayout(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Positive layout controls (punctuation-marked, core Russian words, strong EN->RU context,
	// dominant-clause Pass 2 with <=2-token Latin anchor guard, clause boundaries, and post-layout split/hyphenation).
	layoutCases := []struct {
		in   string
		want string
	}{
		{"fr, 32700", "акб 32700"},
		{"l;b 20", "джи 20"},
		{"rfr 100", "как 100"},
		{"ljv 5", "дом 5"},
		{"xtr", "чек"},
		{"regbnm xtr 500", "купить чек 500"},
		{"h.rpfr ,jkmijq bp njkcnjq rj;b", "рюкзак большой из толстой кожи"},
		{"rjhj,rf cvt jf011", "коробка cvt jf011"},
		{"\"hf kfvgf ufkjutyyfz g9", "Эра лампа галогенная g9"},
		{"gkfnmz cyt;byrb d ltnccrbq cfl", "платья снежинки в детский сад"},
		{"rfktylfhb yfcnjkmyst yf 2027 yf ltjhtdt", "календари настольные на 2027 на дереве"},
		// Attached vs spaced colon/semicolon/ellipsis/punct clause boundaries around numeric SKU codes
		{"496 ctk: regbnm", "496 ctk: купить"},
		{"496 ctk : regbnm", "496 ctk : купить"},
		{"496 ctk; regbnm", "496 ctk; купить"},
		{"496 ctk ; regbnm", "496 ctk ; купить"},
		{"496 cnf: regbnm", "496 cnf: купить"},
		{"496 cnf : regbnm", "496 cnf : купить"},
		{"496 cnf; regbnm", "496 cnf; купить"},
		{"496 cnf ; regbnm", "496 cnf ; купить"},
		{"496 hfl: regbnm", "496 hfl: купить"},
		{"496 hfl : regbnm", "496 hfl : купить"},
		{"496 hfl; regbnm", "496 hfl; купить"},
		{"496 hfl ; regbnm", "496 hfl ; купить"},
		{"496 ctk… regbnm", "496 ctk… купить"},
		{"ctk 496… regbnm", "ctk 496… купить"},
		{"496 ctk... regbnm", "496 ctk... купить"},
		{"496 ctk). regbnm", "496 ctk). купить"},
		{"496 ctk;, regbnm", "496 ctk;, купить"},
		{"496 ctk! regbnm", "496 ctk! купить"},
		{"496 ctk? regbnm", "496 ctk? купить"},
		// Trailing layout letters (';' -> 'ж', '.' -> 'ю') consumed by full conversion must NOT break clauses
		{"yj; b dbkrf", "нож и вилка"},
		{"yj; b", "нож и"},
		{"k.,k. b", "люблю и"},
		// Boundary-exposing trailingPunctOnly cancellations and ambiguous full-punct forms
		{"Casio yj; b regbnm", "Casio yj; и купить"},
		{"Casio yj; ctk 496", "Casio yj; ctk 496"},
		{"Casio pyf. b regbnm", "Casio pyf. и купить"},
		{"Light Effect Key. b regbnm", "Light Effect Key. и купить"},
		{"mx yj; Casio", "mx нож Casio"},
		{"ue; regbnm", "ue; купить"},
		{"regbnm ue;", "купить гуж"},
		{"b; regbnm", "b; купить"},
		{"regbnm b;", "купить и;"},
		// Dominant EN->RU clause Pass 2 away from distant mistyped token
		{"ndjhxtcrbt buhirb kz ltntq 9-10 ktn yf cfqnt", "творческие buhirb kz детей 9-10 лет на сайте"},
		// Ambiguous tokens within <=2 tokens of an immutable Latin anchor (post-cancel bridges, numeric/ambiguous bridges, mirror order, radius-3 & non-anchor controls)
		{"samsung d rfr nfr", "samsung d как так"},
		{"Canon 5 D, rfr regbnm", "Canon 5 D, как купить"},
		{"iphone 5 c rfr regbnm", "iphone 5 c как купить"},
		{"samsung z b rfr nfr", "samsung z b как так"},
		{"rfr regbnm c 5 iphone", "как купить c 5 iphone"},
		{"rfr nfr b z samsung", "как так b z samsung"},
		{"Casio ctk b, rfr regbnm", "Casio ctk b, как купить"},
		{"rfr regbnm b ctk Casio", "как купить b ctk Casio"},
		{"casio ctk c rfr regbnm", "casio ctk c как купить"},
		{"shimano xtr c, rfr regbnm", "shimano xtr c, как купить"},
		{"rfr regbnm c xtr shimano", "как купить c xtr shimano"},
		{"logitech keys c rfr regbnm", "logitech keys c как купить"},
		{"rfr regbnm c keys logitech", "как купить c keys logitech"},
		{"Casio fr, b rfr regbnm", "Casio fr, b как купить"},
		{"Casio, ctk b rfr regbnm", "Casio, ctk b как купить"},
		{"Casio ctk, b rfr regbnm", "Casio ctk, b как купить"},
		{"Casio CTK XTR b rfr regbnm", "Casio CTK XTR и как купить"},
		{"Casio ctk xtr b rfr regbnm", "Casio ctk xtr и как купить"},
		{"logitech keys 5 b rfr regbnm", "logitech keys 5 и как купить"},
		{"Casio #tag b rfr regbnm", "Casio #tag и как купить"},
		{"Casio ось b rfr regbnm", "Casio ось b как купить"},
		// Post-layout 1->2 split, hyphenation, casing, and strict punctuation context boundaries
		{"gjltkrb bp lthtdf yf yjdsqujl vfkmxbre", "поделки из дерева на новый год мальчику"},
		{"rnjnj пришел", "кто-то пришел"},
		{"Rnjnj пришел", "Кто-то пришел"},
		{"YJDSQUJL пришел", "НОВЫЙ ГОД пришел"},
		{"Yjdsqujl пришел", "Новый год пришел"},
		{"regbnmntktajy", "купить телефон"},
		// Post-layout split passes w2 context across plain space, NEVER across sentence/clause punctuation
		{"regbnmntktajy довери", "купить телефон доверия"},
		{"Yjdsqujl. Вручка приехала", "Новый год. Внучка приехала"},
		{"Yjdsqujl! Вручка приехала", "Новый год! Внучка приехала"},
		{"Yjdsqujl, вручка приехала", "Новый год, внучка приехала"},
		{"Yjdsqujl: вручка приехала", "Новый год: внучка приехала"},
		{"Yjdsqujl; вручка приехала", "Новый год; внучка приехала"},
		{"Yjdsqujl\nВручка приехала", "Новый год\nВнучка приехала"},
		{"regbnmntktajy. Довери пять лет", "купить телефон. Дочери пять лет"},
		// Real layout typo in headline
		{"партнеров Rbtdf", "партнеров Киева"},
	}
	for _, prof := range profiles {
		for _, tc := range layoutCases {
			if got := eng.FixWithOptions(tc.in, Options{Profile: prof}); got != tc.want {
				t.Errorf("profile=%v Fix(%q) = %q, want %q", prof, tc.in, got, tc.want)
			}
		}
	}

	// Option flags & differential controls: ByWords, DisableSplit, DisableSegmentation, FixLayout vs Fix.
	if got := eng.FixWithOptions("gjltkrb bp lthtdf yf yjdsqujl vfkmxbre", Options{DisableSplit: true}); got != "поделки из дерева на новыйгод мальчику" {
		t.Errorf("DisableSplit=true got %q", got)
	}
	if got := eng.FixWithOptions("rnjnj пришел", Options{DisableSegmentation: true}); got != "ктото пришел" {
		t.Errorf("DisableSegmentation=true got %q", got)
	}
	diffIn := "regbnmntktajy довери"
	for _, prof := range profiles {
		for _, tc := range []struct {
			name string
			opts Options
			want string
		}{
			{"default", Options{Profile: prof}, "купить телефон доверия"},
			{"by_words", Options{Profile: prof, ByWords: true}, "купить телефон дочери"},
			{"disable_split", Options{Profile: prof, DisableSplit: true}, "купитьтелефон дочери"},
			{"disable_segmentation", Options{Profile: prof, DisableSegmentation: true}, "купитьтелефон дочери"},
		} {
			if got := eng.FixWithOptions(diffIn, tc.opts); got != tc.want {
				t.Errorf("profile=%v %s Fix(%q) = %q, want %q", prof, tc.name, diffIn, got, tc.want)
			}
		}
	}
	if got := eng.FixWithOptions("ctk 496", Options{ByWords: true}); got != "сел 496" {
		t.Errorf("ByWords=true Fix(ctk 496) = %q, want %q", got, "сел 496")
	}

	// Structured Check verification: protected SKU codes produce zero corrections on Latin tokens.
	for _, tc := range []struct {
		in             string
		wantCorrected  string
		wantByteStart  int
		wantByteEnd    int
	}{
		{"496 cnf: regbnm", "496 cnf: купить", 9, 15},
		{"496 cnf; regbnm", "496 cnf; купить", 9, 15},
		{"496 hfl: regbnm", "496 hfl: купить", 9, 15},
		{"496 hfl; regbnm", "496 hfl; купить", 9, 15},
	} {
		res := eng.CheckWithOptions(tc.in, Options{Profile: ProfileSafe})
		if res.Corrected != tc.wantCorrected || len(res.Corrections) != 1 {
			t.Fatalf("Check(%q) = %q (%+v), want %q with 1 correction", tc.in, res.Corrected, res.Corrections, tc.wantCorrected)
		}
		c := res.Corrections[0]
		if c.Word != "regbnm" || c.Corrected != "купить" || c.ByteStart != tc.wantByteStart || c.ByteEnd != tc.wantByteEnd {
			t.Errorf("Check(%q) correction = %+v, want regbnm->купить [%d,%d)", tc.in, c, tc.wantByteStart, tc.wantByteEnd)
		}
	}

	// Emoji / Unicode coordinate parity (UTF-8 bytes, rune Pos/Len, UTF-16 Pos/Len).
	emojiIn := "🚀 yjdsqujl."
	resEmoji := eng.CheckWithOptions(emojiIn, Options{Profile: ProfileSafe})
	if resEmoji.Corrected != "🚀 новый год." || len(resEmoji.Corrections) != 1 {
		t.Fatalf("Check(%q) = %q (%+v)", emojiIn, resEmoji.Corrected, resEmoji.Corrections)
	}
	c0 := resEmoji.Corrections[0]
	if c0.Kind != KindLayout || c0.Word != "yjdsqujl" || c0.Corrected != "новый год" ||
		c0.Pos != 2 || c0.Len != 8 || c0.ByteStart != 5 || c0.ByteEnd != 13 ||
		c0.UTF16Pos != 3 || c0.UTF16Len != 8 {
		t.Errorf("unexpected emoji correction metadata: %+v", c0)
	}

	// Linear-time stress check on a long punctuated Latin+SKU sequence.
	longSeq := strings.Repeat("496 cnf: Casio ctk b, rfr regbnm; ", 200)
	longWant := strings.Repeat("496 cnf: Casio ctk b, как купить; ", 200)
	if got := eng.FixWithOptions(longSeq, Options{Profile: ProfileSafe}); got != longWant {
		t.Errorf("long punctuated sequence mismatch (len got=%d want=%d)", len(got), len(longWant))
	}
}

// TestV057LayoutPunctuationOwnership guards the unified external-suffix & clause-boundary
// contract between evaluateLayoutToken, tokenExternalSuffix, and exposesBoundaryOnCancel.
func TestV057LayoutPunctuationOwnership(t *testing.T) {
	eng := loadV057Model(t)
	model := eng.loadSnapshot().model

	cases := []struct {
		raw          string
		wantConvert  bool
		wantAmbig    bool
		wantSuffix   string
		wantBoundary bool
		wantExpose   bool
	}{
		{"cnf:", true, false, ":", true, false},
		{"hfl;", true, false, ";", true, false},
		{"ctk;,", true, false, ";,", true, false},
		{"yj;", true, false, "", false, true},
		{"l;b", true, false, "", false, false},
		{"fr,", true, false, "", false, false},
		{"k.,k.", true, false, "", false, false},
		{"Key.", false, false, ".", true, false},
		{"pyf.", true, false, "", false, true},
		{"ue;", false, true, ";", true, false},
		{"ue:", false, true, ":", true, false},
		{"b,", false, true, ",", false, false},
		{"b;", false, true, ";", true, false},
	}
	for _, tc := range cases {
		tok := token{Text: tc.raw, Kind: tokWord, ByteStart: 0, ByteEnd: len(tc.raw)}
		dec := eng.evaluateLayoutToken(tok, Options{}, true, model)
		if dec.convert != tc.wantConvert || dec.ambiguous != tc.wantAmbig {
			t.Errorf("evaluateLayoutToken(%q) convert=%v ambig=%v, want convert=%v ambig=%v (dec=%+v)",
				tc.raw, dec.convert, dec.ambiguous, tc.wantConvert, tc.wantAmbig, dec)
		}
		gotSuffix := tokenExternalSuffix(tok, dec)
		if gotSuffix != tc.wantSuffix {
			t.Errorf("tokenExternalSuffix(%q, D0) = %q, want %q", tc.raw, gotSuffix, tc.wantSuffix)
		}
		if gotB := hasClauseBoundary(gotSuffix); gotB != tc.wantBoundary {
			t.Errorf("hasClauseBoundary(suffix(%q)) = %v, want %v", tc.raw, gotB, tc.wantBoundary)
		}
		if gotE := exposesBoundaryOnCancel(tok, dec); gotE != tc.wantExpose {
			t.Errorf("exposesBoundaryOnCancel(%q) = %v, want %v", tc.raw, gotE, tc.wantExpose)
		}
	}

	// Verify synthetic post-cancel suffixes for trailingPunctOnly tokens.
	for _, tc := range []struct {
		raw        string
		wantCancel string
		wantBound  bool
	}{
		{"pyf.", ".", true},
		{"yj;", ";", true},
		{"fr,", ",", false},
	} {
		tok := token{Text: tc.raw, Kind: tokWord, ByteStart: 0, ByteEnd: len(tc.raw)}
		got := tokenExternalSuffix(tok, layoutDecision{})
		if got != tc.wantCancel || hasClauseBoundary(got) != tc.wantBound {
			t.Errorf("post-cancel tokenExternalSuffix(%q) = %q (bound=%v), want %q (bound=%v)",
				tc.raw, got, hasClauseBoundary(got), tc.wantCancel, tc.wantBound)
		}
	}
}

// TestV057SverhCompoundPrefix guards adding "сверх" to isRussianCompoundPrefix and
// isSolidRussianCompoundPrefix in segment.go: OOV solid compounds ("сверхвыручка",
// "сверхнагрузка", "сверхрентабельность") and "на сверхдоходы физических лиц" are never
// falsely split, while bigram-backed glued prepositional phrases ("сверхнормы" -> "сверх нормы",
// "сверхплана" -> "сверх плана", "сверхлимита" -> "сверх лимита") still split cleanly.
func TestV057SverhCompoundPrefix(t *testing.T) {
	eng := loadV057Model(t)

	keepBothProfiles := []string{
		"В парламент внесен законопроект о налоге на сверхдоходы физических лиц",
		"на сверхдоходы физических лиц",
		"сверхвыручка",
		"сверхнагрузка",
		"сверхрентабельность",
		"сверхпопулярность",
		"сверхожидания",
		"налогообложение на сверхвыручку компаний",
	}

	profiles := []Profile{ProfileSafe, ProfileBalanced}
	for _, prof := range profiles {
		for _, in := range keepBothProfiles {
			res := eng.CheckWithOptions(in, Options{Profile: prof})
			if res.Changed || res.Corrected != in {
				t.Errorf("profile=%v Check(%q) changed -> %q (%+v)", prof, in, res.Corrected, res.Corrections)
			}
		}
	}

	// Verify OOV сверх* compounds rely purely on the prefixoid guard (not vocabulary lookup).
	for _, oov := range []string{"сверхвыручка", "сверхвыручку", "сверхрентабельность", "сверхпопулярность"} {
		if eng.InVocab(oov) {
			t.Errorf("expected %q to be OOV (protected by сверх prefixoid guard), got InVocab=true", oov)
		}
	}

	// Bigram-backed prepositional glued phrases must still split.
	for _, prof := range profiles {
		for _, tc := range []struct{ in, want string }{
			{"сверхнормы", "сверх нормы"},
			{"сверхплана", "сверх плана"},
			{"сверхлимита", "сверх лимита"},
		} {
			if got := eng.FixWithOptions(tc.in, Options{Profile: prof}); got != tc.want {
				t.Errorf("profile=%v Fix(%q) = %q, want %q", prof, tc.in, got, tc.want)
			}
		}
	}
}

// TestV057LexiconPublicNamesAndRulemmaSync guards all v0.5.7 (model 2026.12.13)
// Layer-2 dictionary additions and rulemma v0.8.5 (2026.12.15) sync in both Safe and Balanced.
func TestV057LexiconPublicNamesAndRulemmaSync(t *testing.T) {
	eng := loadV057Model(t)

	keepBothProfiles := []string{
		// Completed oblique paradigms for existing tech terms
		"мужчина ехал на электросамокате по набережной",
		"передвижение на электросамокатах ограничили",
		"управление электросамокатом в парке",
		"турнир по паделу прошел на паделе в зале",
		"силиконовый молд и формы для молде и молду",
		"тональный кушон в кушоне",
		"новый шоппер и покупка в шоппере",
		"хелат магния в хелате",
		"трегер на трегере",
		// Audited everyday & media paradigms
		"законопроект о налоге на сверхдоходы физических лиц",
		"в ведомстве рассказали о ночном сбитии беспилотников",
		"аналитики обсудили политические хотелки сторон",
		"пока за окном дубак, выращиваем зелень дома",
		"щенка американской акиты нашли волонтеры",
		"после условки гражданин вернулся домой",
		"на провокацию сразу прилетела ответка",
		// Attested -ннее comparative adjectives
		"специалисты стали востребованнее на рынке труда",
		"рацион стал сбалансированнее, а эффект выраженнее",
		"решения стали осмысленнее, структурированнее и продуманнее",
		"позиция стала взвешеннее и уравновешеннее",
		// Public surnames & names strictly in Layer 2
		"Лепсу нагадали перемены в новом году",
		"Роднина оценила новую инициативу",
		"Навка рассказала о подготовке шоу",
		"Ямаль получил травму перед матчем",
		"Никола Зимний отмечается 19 декабря",
		"Визит Никола Пашиняна на выставку",
		"ролик про сикс севен стал популярным",
		// rulemma v0.8.5 (2026.12.15) sync: кран-букса*
		"замена кран-буксы в смесителе",
		"подобрать кран-буксу для крана",
		"износ резиновых кран-букс и прокладок",
	}

	profiles := []Profile{ProfileSafe, ProfileBalanced}
	for _, prof := range profiles {
		for _, in := range keepBothProfiles {
			res := eng.CheckWithOptions(in, Options{Profile: prof})
			if res.Changed || res.Corrected != in {
				t.Errorf("profile=%v Check(%q) changed -> %q (%+v)", prof, in, res.Corrected, res.Corrections)
			}
		}
	}

	// Open Core & Zero-Harm negative controls:
	//  - "могнут" stays outside vocabulary so real typo "могнут -> могут" still fixes;
	//  - "подобности -> подробности" real typo still fixes;
	//  - commercial archaic brand "холодъ" is NOT in public vocabulary, but protected via WithWhitelist.
	if eng.InVocab("могнут") {
		t.Errorf("InVocab(могнут) = true, want false")
	}
	if eng.InVocab("холодъ") {
		t.Errorf("InVocab(холодъ) = true, want false (Open Core private brand)")
	}
	for _, prof := range profiles {
		if got := eng.FixWithOptions("они могнут прийти", Options{Profile: prof}); got != "они могут прийти" {
			t.Errorf("profile=%v Fix(могнут) = %q, want %q", prof, got, "они могут прийти")
		}
		if got := eng.FixWithOptions("новые подобности происшествия", Options{Profile: prof}); got != "новые подробности происшествия" {
			t.Errorf("profile=%v Fix(подобности) = %q, want %q", prof, got, "новые подробности происшествия")
		}
	}
	wlEng := eng.WithWhitelist("холодъ")
	for _, prof := range profiles {
		in := "производитель мороженого холодъ"
		if got := wlEng.FixWithOptions(in, Options{Profile: prof}); got != in {
			t.Errorf("profile=%v WithWhitelist(холодъ) changed %q -> %q", prof, in, got)
		}
	}

	// Verify exact Layer 1 vs Layer 2 placement against model/unigrams.tsv.gz.
	f, err := os.Open("model/unigrams.tsv.gz")
	if err != nil {
		t.Fatalf("open model/unigrams.tsv.gz: %v", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gz.Close()
	layer1 := make(map[string]struct{}, 65000)
	sc := bufio.NewScanner(gz)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if tab := strings.IndexByte(line, '\t'); tab > 0 {
			layer1[line[:tab]] = struct{}{}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan unigrams.tsv.gz: %v", err)
	}

	strictLayer2 := []string{
		// Public surnames & names (28)
		"лепс", "лепса", "лепсу", "лепсом", "лепсе",
		"роднина", "родниной", "родниною", "роднину", "роднине",
		"навка", "навки", "навке", "навку", "навкой", "навкою",
		"ямаль", "ямаля", "ямалю", "ямалем",
		"никола", "николы", "николе", "николу", "николой", "николою",
		"севен", "сикс",
		// Completed oblique tech forms (37)
		"электросамокату", "электросамокатом", "электросамокате", "электросамокатам", "электросамокатами", "электросамокатах",
		"паделе",
		"молду", "молде", "молдам", "молдами", "молдах",
		"кушону", "кушоном", "кушоне", "кушонов", "кушонам", "кушонами", "кушонах",
		"трегеру", "трегером", "трегере", "трегеров", "трегерам", "трегерами", "трегерах",
		"шопперу", "шоппером", "шоппере", "шопперам", "шопперами", "шопперах",
		"хелату", "хелате", "хелатам", "хелатами", "хелатах",
		// Curated everyday/media paradigms (64)
		"сверхдоход", "сверхдохода", "сверхдоходу", "сверхдоходом", "сверхдоходе",
		"сверхдоходы", "сверхдоходов", "сверхдоходам", "сверхдоходами", "сверхдоходах",
		"сбитие", "сбития", "сбитию", "сбитием", "сбитии", "сбитий", "сбитиям", "сбитиями", "сбитиях",
		"ответка", "ответки", "ответке", "ответку", "ответкой", "ответкою", "ответок", "ответкам", "ответками", "ответках",
		"хотелка", "хотелки", "хотелке", "хотелку", "хотелкой", "хотелкою", "хотелок", "хотелкам", "хотелками", "хотелках",
		"акита", "акиты", "аките", "акиту", "акитой", "акитою", "акит", "акитам", "акитами", "акитах",
		"условка", "условки", "условке", "условку", "условкой", "условкою", "условок", "условкам", "условками", "условках",
		"дубак", "дубака", "дубаку", "дубаком", "дубаке",
		// Attested -ннее comparatives (12)
		"востребованнее", "сбалансированнее", "выраженнее", "осмысленнее",
		"структурированнее", "расслабленнее", "распространеннее", "продуманнее",
		"взвешеннее", "уравновешеннее", "раскрепощеннее", "приземленнее",
		// rulemma v0.8.5 (2026.12.15) modern lexicon sync (9)
		"кран-букс", "кран-букса", "кран-буксам", "кран-буксами", "кран-буксах",
		"кран-буксе", "кран-буксой", "кран-буксу", "кран-буксы",
	}
	seen := make(map[string]struct{}, len(strictLayer2))
	for _, s := range strictLayer2 {
		if _, dup := seen[s]; dup {
			t.Fatalf("duplicate entry %q in strictLayer2 slice", s)
		}
		seen[s] = struct{}{}
	}
	if len(seen) != 150 {
		t.Fatalf("expected 150 unique Layer-2 forms, got %d", len(seen))
	}
	for _, s := range strictLayer2 {
		if _, found := layer1[s]; found {
			t.Errorf("Layer-2 form %q leaked into Layer 1 unigrams.tsv.gz", s)
		}
		if !eng.InVocab(s) {
			t.Errorf("Layer-2 form %q missing from Layer 2 valid_words", s)
		}
		for _, prof := range profiles {
			if res := eng.CheckWithOptions(s, Options{Profile: prof}); res.Changed || res.Corrected != s {
				t.Errorf("profile=%v Check(%q) changed -> %q", prof, s, res.Corrected)
			}
		}
	}
	// Pre-existing Layer-1 forms must remain in Layer 1 (e.g. "ямале", "электросамокат").
	for _, l1 := range []string{"ямале", "электросамокат", "электросамоката", "электросамокаты", "электросамокатов"} {
		if _, found := layer1[l1]; !found {
			t.Errorf("pre-existing Layer-1 form %q disappeared from unigrams.tsv.gz", l1)
		}
	}
}
