package ruspell

import "testing"

// TestV045WeightedEditCostRules verifies the three Russian error-model rules added in v0.4.5:
//  1. Pleophonic echo-vowel insertion (о[л/р]о, е[л/р]е) strictly for na >= 5 before a Cyrillic consonant:
//     "проволка" -> "проволока" (0.48) beats keyboard substitution "проводка" (0.60),
//     while 4-letter "голд" -> "голод" and non-consonant boundaries ("абор-ка" -> "аборо-ка") keep 0.85.
//  2. Non-adjacent skip-1 metathesis (X Y Z <-> Z Y X) strictly for equal-length words
//     with len >= 8 and non-final swap (d2 < n-1), taking min(dp, costSkip1Metathesis).
//  3. Final sibilant pluralia tantum ending (-ша/-жа/-ча/-ща -> -ши/-жи/-чи/-щи)
//     strictly for equal-length words with len >= 6 ("беруша"/"бируша" -> "беруши").
func TestV045WeightedEditCostRules(t *testing.T) {
	// 1. Pleophonic echo-vowel insertion
	if got := WeightedEditCost("проволка", "проволока"); got != costPleophonicVowel {
		t.Errorf("WeightedEditCost(проволка, проволока) = %.3f, want %.3f", got, costPleophonicVowel)
	}
	if got := WeightedEditCost("проволка", "проводка"); got <= costPleophonicVowel {
		t.Errorf("WeightedEditCost(проволка, проводка) = %.3f, must be > %.3f", got, costPleophonicVowel)
	}
	for _, tc := range []struct {
		a, b string
		want float64
	}{
		{"проволку", "проволоку", costPleophonicVowel},
		{"сковордка", "сковородка", costPleophonicVowel},
		{"хоршо", "хорошо", costPleophonicVowel},
		{"голд", "голод", costInsert},         // len=4 excluded from pleophonic rule
		{"абор-ка", "аборо-ка", costInsert},   // hyphen is not a Cyrillic consonant
		{"абор1ка", "аборо1ка", costInsert},   // digit is not a Cyrillic consonant
	} {
		if got := WeightedEditCost(tc.a, tc.b); got != tc.want {
			t.Errorf("WeightedEditCost(%q, %q) = %.3f, want %.3f", tc.a, tc.b, got, tc.want)
		}
	}

	// 2. Skip-1 metathesis (len >= 8, d2 < n-1, never worse than DP)
	for _, tc := range []struct {
		a, b string
	}{
		{"скороводка", "сковородка"},
		{"дифеците", "дефиците"},
		{"субедного", "судебного"},
		{"аппатарной", "аппаратной"},
	} {
		if got := WeightedEditCost(tc.a, tc.b); got != costSkip1Metathesis {
			t.Errorf("WeightedEditCost(%q, %q) = %.3f, want %.3f", tc.a, tc.b, got, costSkip1Metathesis)
		}
	}
	// Genuine skip-1 pair at d1=0, d2=2 with cheaper DP (2 * 0.15 = 0.30 < 0.85):
	// verifies both d1==0 matching in isSkip1Metathesis and min(dp, costSkip1Metathesis).
	if !isSkip1Metathesis([]rune("еаёбвгдж"), []rune("ёаебвгдж")) {
		t.Fatalf("isSkip1Metathesis(еаёбвгдж, ёаебвгдж) = false, want true")
	}
	if got := WeightedEditCost("еаёбвгдж", "ёаебвгдж"); got != 0.30 {
		t.Errorf("WeightedEditCost(еаёбвгдж, ёаебвгдж) = %.3f, want 0.30", got)
	}
	// Guardrails: len=7 ("чайкина") and 8-rune final-rune swap (d2==n-1: "атеннеси"/"атеннисе")
	if got := WeightedEditCost("чайкина", "чайника"); got <= costSkip1Metathesis {
		t.Errorf("WeightedEditCost(чайкина, чайника) = %.3f, want > %.3f (len=7 guard)", got, costSkip1Metathesis)
	}
	if isSkip1Metathesis([]rune("атеннеси"), []rune("атеннисе")) {
		t.Fatalf("isSkip1Metathesis(атеннеси, атеннисе) = true, want false (final-rune guard)")
	}
	if got := WeightedEditCost("атеннеси", "атеннисе"); got != 1.10 {
		t.Errorf("WeightedEditCost(атеннеси, атеннисе) = %.3f, want 1.10 (final-rune guard: 2*0.55)", got)
	}

	// 3. Final sibilant pluralia tantum ending (len >= 6)
	if got := WeightedEditCost("беруша", "беруши"); got != costSibilantPluralEnd {
		t.Errorf("WeightedEditCost(беруша, беруши) = %.3f, want %.3f", got, costSibilantPluralEnd)
	}
	if got := WeightedEditCost("бируша", "беруши"); got != 1.00 {
		t.Errorf("WeightedEditCost(бируша, беруши) = %.3f, want 1.00", got)
	}
	// Short words (< 6 runes) must NOT get cheap -ша -> -ши rewrite
	if got := WeightedEditCost("груша", "груши"); got != costGenericSub {
		t.Errorf("WeightedEditCost(груша, груши) = %.3f, want %.3f", got, costGenericSub)
	}
	if got := WeightedEditCost("каша", "каши"); got != costGenericSub {
		t.Errorf("WeightedEditCost(каша, каши) = %.3f, want %.3f", got, costGenericSub)
	}
}

// TestV045ValidSetDoubleCollapseGuardrails directly tests collectValidSetDoubleCollapses
// on an isolated validSet (no top-65k unigrams) to verify strict Russian orthographic patterns
// and dual morphological evidence guards.
func TestV045ValidSetDoubleCollapseGuardrails(t *testing.T) {
	vs := buildValidSetFromWords([]string{
		// Valid targets & positive base adjectives
		"утиный", "гусиный", "бешеный", "бешено",
		"распродаже", "расползаться", "магическое", "ответственен",
		// Counter-evidence bases and non-target words that MUST NOT trigger collapse
		"кабала", "йоханесбург", "самосознание", "тростит",
		"завуалированный", "завуалировано",
		"десятинный", "десятиной",
		"тахиной", "тисненый",
		"ардены", "рострой", "ариана",
		"сорное", "палет", "алексан", "стендоф", "кауфман",
		"штолен", "гарет", "берета", "галоп",
	})
	m := &unigramModel{validSet: vs}

	// Must recover verified Russian orthographic double-consonant typos
	for _, tc := range []struct {
		in, want string
	}{
		{"утинный", "утиный"},
		{"гусинный", "гусиный"},
		{"бешенно", "бешено"},
		{"расспродаже", "распродаже"},
		{"рассползаться", "расползаться"},
		{"магичесское", "магическое"},
		{"ответственнен", "ответственен"},
	} {
		var cands []Candidate
		m.collectValidSetDoubleCollapses([]rune(tc.in), "", "", false, 3.8, &cands)
		if len(cands) != 1 || cands[0].Word != tc.want || cands[0].Cost != costDoubleLetter {
			t.Errorf("collectValidSetDoubleCollapses(%q) = %+v, want [{Word:%q Cost:%.2f}]", tc.in, cands, tc.want, costDoubleLetter)
		}
	}

	// Must NEVER collapse double vowels, loanwords, names, or legitimate -нн- forms
	for _, tc := range []struct {
		reason string
		in     string
	}{
		{"loanword_bb", "каббала"},
		{"proper_name_nn", "йоханнесбург"},
		{"compound_vowel_oo", "самоосознание"},
		{"mineral_vowel_oo", "троостит"},
		{"adv_with_nn_base", "завуалированно"},
		{"adj_with_nn_base", "десятинной"},
		{"noun_ina_no_adj_base", "тахинной"},
		{"full_participle_enny", "тисненный"},
		{"proper_name_len7_y", "арденны"},
		{"proper_name_ross", "росстрой"},
		{"female_name_anna", "арианна"},
		{"leading_double", "ссорное"},
		{"trailing_double_tt", "палетт"},
		{"trailing_double_nn", "алексанн"},
		{"trailing_double_ff", "стендофф"},
		{"foreign_ff", "кауффман"},
		{"len7_ll", "штоллен"},
		{"len6_rr", "гаррет"},
		{"len7_tt", "беретта"},
		{"len6_ll", "галлоп"},
	} {
		var cands []Candidate
		m.collectValidSetDoubleCollapses([]rune(tc.in), "", "", false, 3.8, &cands)
		if len(cands) != 0 {
			t.Errorf("collectValidSetDoubleCollapses[%s](%q) = %+v, want empty", tc.reason, tc.in, cands)
		}
	}
}

// TestV045FieldFeedbackAndZeroHarm verifies all feedback cases closed in v0.4.5,
// Layer-2 double-letter collapse guardrails, Zero-Harm translit/name preservation,
// and rulemma v0.6.4 (dict 2026.12.6) lexicon sync in model 2026.12.5.
func TestV045FieldFeedbackAndZeroHarm(t *testing.T) {
	eng, err := Load("model")
	if err != nil {
		t.Fatalf("Load(model): %v", err)
	}
	bal := eng.WithOptions(Options{Profile: ProfileBalanced})

	// 1. Positive typo fixes required in BOTH ProfileSafe and ProfileBalanced
	mustFix := []struct {
		name string
		in   string
		want string
	}{
		{"provolka_attr", "проволка стальная", "проволока стальная"},
		{"provolka_attr_rev", "стальная проволка", "стальная проволока"},
		{"provolka_acc", "купить проволку", "купить проволоку"},
		{"provolka_bare", "проволка", "проволока"},
		{"provolka_gen", "моток проволки", "моток проволоки"},
		{"provolka_ins", "вязальной проволкой", "вязальной проволокой"},
		{"provolka_title", "Проволка стальная", "Проволока стальная"},
		{"skorovodka", "скороводка антипригарная", "сковородка антипригарная"},
		{"skorovodka_upper", "СКОРОВОДКА", "СКОВОРОДКА"},
		{"skovordka_pleophony", "сковордка антипригарная", "сковородка антипригарная"},
		{"katridzh_sg", "катридж для принтера", "картридж для принтера"},
		{"katridzh_pl", "катриджи для принтера", "картриджи для принтера"},
		{"utinny_after", "пух утинный", "пух утиный"},
		{"utinny_before", "утинный пух", "утиный пух"},
		{"gusinny", "гусинный пух", "гусиный пух"},
		{"kozhanny", "кожанный ремень", "кожаный ремень"},
		{"rassprodazha_validset", "купить на расспродаже", "купить на распродаже"},
		{"rasstayala_validset", "снежинка расстаяла", "снежинка растаяла"},
		{"beshenno_validset", "бешенно стучит", "бешено стучит"},
		{"oslinnaya_validset", "ослинная поклажа", "ослиная поклажа"},
		{"magicheskoe_validset", "магичесское кольцо", "магическое кольцо"},
		{"otvetstvennen_validset", "он ответственнен", "он ответственен"},
		{"mogushchestvennen_validset", "он могущественнен", "он могущественен"},
		{"birusha", "бируша для сна", "беруши для сна"},
		{"birusha_upper", "БИРУША ДЛЯ СНА", "БЕРУШИ ДЛЯ СНА"},
		{"birushi", "бируши для сна", "беруши для сна"},
		{"berusha", "беруша для сна", "беруши для сна"},
		{"kisson", "киссон для скважины", "кессон для скважины"},
		{"difecite_skip1", "в дифеците", "в дефиците"},
		{"subednogo_skip1", "субедного заседания", "судебного заседания"},
		{"appatarnoj_skip1", "аппатарной части", "аппаратной части"},
	}

	for _, tc := range mustFix {
		if got := eng.Fix(tc.in); got != tc.want {
			t.Errorf("Safe Fix[%s](%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
		if got := bal.Fix(tc.in); got != tc.want {
			t.Errorf("Balanced Fix[%s](%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}

	// 2. Zero-Harm negative controls preserved in BOTH ProfileSafe and ProfileBalanced
	preserveBoth := []struct {
		name string
		in   string
	}{
		{"kabbala_phrase", "Иудейская каббала"},
		{"kabbala_bare", "каббала"},
		{"johannesburg", "Йоханнесбург"},
		{"samoosoznanie", "самоосознание"},
		{"troostit", "троостит"},
		{"zavualirovanno", "говорил завуалированно"},
		{"vozderzhanno", "говорил воздержанно"},
		{"vyderzhanno", "ответил выдержанно"},
		{"vymuchenno", "улыбнулся вымученно"},
		{"desyatinnoy", "у десятинной церкви"},
		{"takhinnoy", "вкус тахинной халвы"},
		{"tisnenny", "тисненный золотом переплет"},
		{"rosstroy", "компания Росстрой"},
		{"ardenny_phrase", "Мы проехали через Арденны."},
		{"tennessee_double_ss", "штат Теннесси"},
		{"arianna_name", "Арианна"},
		{"noel_valid", "ноэль"},
		{"noel_phrase", "Рождественский ноэль"},
		{"stollen_guard", "немецкий штоллен"},
		{"garret_guard", "гаррет"},
		{"kauffman_ff_guard", "кауффман"},
		{"translit_bluetuz", "блютуз колонка"},
		{"translit_bluetus", "блютус колонка"},
		{"translit_chellendzh", "челлендж"},
		{"translit_chelendzh", "челендж"},
		{"translit_glutamin", "глутамин"},
		{"translit_glyutamin", "глютамин"},
		{"translit_dekstron", "масло декстрон"},
		{"translit_dikstron", "масло дикстрон"},
	}
	for _, tc := range preserveBoth {
		if got := eng.Fix(tc.in); got != tc.in {
			t.Errorf("Safe Fix[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
		if res := eng.Check(tc.in); res.Changed {
			t.Errorf("Safe Check[%s](%q).Changed = true (corrected=%q), want false", tc.name, tc.in, res.Corrected)
		}
		if got := bal.Fix(tc.in); got != tc.in {
			t.Errorf("Balanced Fix[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
		if res := bal.Check(tc.in); res.Changed {
			t.Errorf("Balanced Check[%s](%q).Changed = true (corrected=%q), want false", tc.name, tc.in, res.Corrected)
		}
	}

	// 3. Zero-Harm negative controls preserved in ProfileSafe
	preserveSafe := []struct {
		name string
		in   string
	}{
		{"gold_len4_guard", "карта голд"},
		{"chaikina_len7_guard", "улица чайкина"},
		{"tennessee_final_guard", "штат Теннеси"},
		{"beretta_guard", "беретта"},
		{"ssornoe_leading_guard", "ссорное дело"},
		{"palett_trailing_guard", "палетт"},
	}
	for _, tc := range preserveSafe {
		if got := eng.Fix(tc.in); got != tc.in {
			t.Errorf("Safe Fix[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
	}

	// 4. Model 2026.12.5 vocabulary sync (rulemma v0.6.4 dict=2026.12.6 + household/abbrevs)
	wantInVocab := []string{
		"впн", "усб", "пвз", "гкл", "гвл", "чпу", "шим", "ттх",
		"превью", "ревью", "бад", "небыстро", "ноэль", "арденны",
		"сковородка", "картридж", "утиный", "беруши", "кессон",
	}
	for _, w := range wantInVocab {
		if !eng.InVocab(w) {
			t.Errorf("InVocab(%q) = false, want true in model 2026.12.5", w)
		}
	}

	// 5. All 7 newly banned typos MUST NOT be valid in model 2026.12.5
	wantNotInVocab := []string{
		"проволка", "скороводка", "катридж", "утинный", "бируша", "бируши", "киссон",
	}
	for _, w := range wantNotInVocab {
		if eng.InVocab(w) {
			t.Errorf("InVocab(%q) = true, want false (MUST_NOT_BE_VALID)", w)
		}
	}
}
