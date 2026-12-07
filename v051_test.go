package ruspell

import "testing"

// TestV051LayoutBoundariesAndFeedback verifies all v0.5.1 Zero-Harm improvements and
// model 2026.12.7 additions across loaded-model (Safe/Balanced) and no-model New() modes:
//  1. Punctuation QWERTY tokens require a known Russian target (eliminating OOV gibberish
//     such as `"Greige`, `<str`, `nbsp;The`, `result.jpg"`, `o'stin`, `b.well`, `dr.joys`).
//  2. Tokenizer trims unpaired outer `"` around URLs/filenames (`result.jpg"` -> tokURL)
//     and strips paired outer straight `"` spanning multi-word phrases on the same line
//     (`"ghbdtn vbh"`, `"vbh ghbdtn"`, `"ghbdtn, vbh!"`, `08 "Greige topaz"`) while keeping
//     genuinely unpaired `"nj` ("Это") / `"rhfy` ("Экран") and quoted emails intact.
//  3. Clause-level Latin-phrase guard suppresses English-plausible collisions within
//     distance <= 2 along a contiguous plain-space Latin run anchored by an independent
//     Latin word (len >= 3): `logitech mx keys s`, `keys mx logitech`, while preserving
//     mixed queries (`купить iphone ntktajy`, `samsung xt[jk`, `asus regbnm`).
//  4. 4-letter English-plausible tokens mapping only to freq=0 valid_words (`nerf` -> `тука`)
//     are downgraded to ambiguous so they are never corrupted standalone.
//  5. Layer-2 protective vocabulary includes verified declinable NOUN,Abbr paradigms
//     (`вузов`, `загсов`, `гостов`, ...), rulemma 2026.12.9 lexicon sync (+156 forms),
//     and audited modern Russian/technical paradigms without polluting Layer 1 targets.
func TestV051LayoutBoundariesAndFeedback(t *testing.T) {
	eng, err := Load("model")
	if err != nil {
		t.Fatalf("Load(model): %v", err)
	}
	bal := eng.WithOptions(Options{Profile: ProfileBalanced})
	thin := New()

	// 1. Punctuation OOV gibberish must stay untouched in Safe, Balanced, AND no-model New(),
	//    both standalone and adjacent to a strong EN->RU token ("ghbdtn").
	preserveLayoutAll := []struct {
		name string
		in   string
	}{
		{"leading_quote_greige", `"Greige`},
		{"greige_full_headline", `Самый нежный скульптор: Shiseido Color + Glow Enhancer в оттенке 08 "Greige topaz"`},
		{"truncated_tag_str", `<str`},
		{"entity_fragment_nbsp_the", `nbsp;The`},
		{"filename_trailing_quote", `result.jpg"`},
		{"filename_trailing_quote_comma", `result.jpg",`},
		{"brand_apostrophe_ostin", `o'stin`},
		{"brand_dot_bwell", `b.well`},
		{"brand_dot_drjoys", `dr.joys`},
		{"quoted_email_intact", `"ghbdtn vbh"@example.com`},
		{"empty_quotes", `""`},
		{"short_quoted_pairs", `"a" "b"`},
		{"nerf_standalone", `nerf`},
		{"nerf_in_ru_query", `купить бластер nerf`},
	}
	for _, tc := range preserveLayoutAll {
		if got := eng.FixLayout(tc.in); got != tc.in {
			t.Errorf("Safe FixLayout[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
		if got := eng.Fix(tc.in); got != tc.in {
			t.Errorf("Safe Fix[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
		if got := bal.Fix(tc.in); got != tc.in {
			t.Errorf("Balanced Fix[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
		if got := thin.FixLayout(tc.in); got != tc.in {
			t.Errorf("Thin FixLayout[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
	}

	// 4-letter vowelless Latin acronyms/IDs are guarded when a dictionary model is loaded (model != nil).
	preserveLayoutLoaded := []struct {
		name string
		in   string
	}{
		{"acronym_tpms", `tpms`},
		{"acronym_zphc", `zphc`},
		{"acronym_gspd", `gspd`},
		{"fctl_standalone", `Fctl`},
	}
	for _, tc := range preserveLayoutLoaded {
		if got := eng.FixLayout(tc.in); got != tc.in {
			t.Errorf("Safe FixLayout[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
		if got := eng.Fix(tc.in); got != tc.in {
			t.Errorf("Safe Fix[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
		if got := bal.Fix(tc.in); got != tc.in {
			t.Errorf("Balanced Fix[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
	}

	// Verify exact tokURL classification and byte boundary before trailing `"` on `result.jpg"`.
	urlInput := `result.jpg"`
	urlToks := tokenize(urlInput)
	if len(urlToks) != 1 || urlToks[0].Kind != tokURL || urlToks[0].Text != "result.jpg" ||
		urlToks[0].ByteStart != 0 || urlToks[0].ByteEnd != len("result.jpg") {
		t.Fatalf("tokenize(%q) = %+v, want single tokURL 'result.jpg' [0:%d]", urlInput, urlToks, len("result.jpg"))
	}

	// Rejected punctuation OOV must NOT become ambiguous even next to strong EN->RU ("ghbdtn").
	adjCases := []struct {
		in   string
		want string
	}{
		{`ghbdtn o'stin`, `привет o'stin`},
		{`ghbdtn b.well`, `привет b.well`},
		{`ghbdtn dr.joys`, `привет dr.joys`},
		{`ghbdtn "Greige`, `привет "Greige`},
		{`ghbdtn <str`, `привет <str`},
		{`ghbdtn nbsp;The`, `привет nbsp;The`},
		{`ghbdtn result.jpg"`, `привет result.jpg"`},
	}
	for _, tc := range adjCases {
		if got := eng.FixLayout(tc.in); got != tc.want {
			t.Errorf("Safe FixLayout(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got := thin.FixLayout(tc.in); got != tc.want {
			t.Errorf("Thin FixLayout(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// 2. Positive real QWERTY layout words & multi-word paired straight quotes (both model & New()).
	positiveLayoutBoth := []struct {
		name string
		in   string
		want string
	}{
		{"unpaired_eto", `"nj`, `Это`},
		{"unpaired_ekran", `"rhfy`, `Экран`},
		{"unpaired_before_quoted_ru", `"nj и "слово"`, `Это и "слово"`},
		{"paired_two_words", `"ghbdtn vbh"`, `"привет мир"`},
		{"paired_no_emir_trap", `"vbh ghbdtn"`, `"мир привет"`},
		{"paired_with_punct", `"ghbdtn, vbh!"`, `"привет, мир!"`},
		{"paired_with_trailing_comma", `"ghbdtn vbh", и тест`, `"привет мир", и тест`},
		{"paired_after_cyrillic_prefix", `Скажи "ghbdtn vbh"`, `Скажи "привет мир"`},
		{"ru_word_then_ascii_close_quote", `"текст vbh"`, `"текст мир"`},
		{"horosho", `[jhjij`, `хорошо`},
		{"rabota", `hf,jnf`, `работа`},
		{"pozhaluysta", `gj;fkeqcnf`, `пожалуйста`},
		{"lyublyu", `k.,k.`, `люблю`},
		{"hleb", `[kt,`, `хлеб`},
		{"znayu", `pyf.`, `знаю`},
		{"bank", `<fyr`, `Банк`},
		{"bolshe", `<jkmit`, `Больше`},
		{"nabor_caps", `YF,JH`, `НАБОР`},
		{"obuv_caps", `J,EDM`, `ОБУВЬ`},
		{"nebo_caps", `YT<J`, `НЕБО`},
		{"privet_mir_punct", `Ghbdtn, vbh!`, `Привет, мир!`},
		{"two_separate_quotes", `"ghbdtn" "vbh"`, `"привет" "мир"`},
		{"multiline_unpaired_no_leak", "\"nj\n\"rhfy", "Это\nЭкран"},
		{"multiline_html_comment_resets_quotes_lf", "\"nj <!-- x\ny --> vbh\"", "Это <!-- x\ny --> vbh\""},
		{"multiline_html_comment_resets_quotes_crlf", "\"nj <!-- x\r\ny --> vbh\"", "Это <!-- x\r\ny --> vbh\""},
	}
	for _, tc := range positiveLayoutBoth {
		if got := eng.FixLayout(tc.in); got != tc.want {
			t.Errorf("Safe FixLayout[%s](%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
		if got := eng.Fix(tc.in); got != tc.want {
			t.Errorf("Safe Fix[%s](%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
		if got := thin.FixLayout(tc.in); got != tc.want {
			t.Errorf("Thin FixLayout[%s](%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
	// Mixed-script word requires loaded dictionary verification.
	if got := eng.Fix("обhf,jnrf"); got != "обработка" {
		t.Errorf("Safe Fix(обhf,jnrf) = %q, want обработка", got)
	}

	// Verify exact Correction.Word and byte/rune/UTF-16 offsets after multibyte Cyrillic prefix.
	prefText := `Скажи "ghbdtn vbh"`
	prefRes := eng.Check(prefText)
	if prefRes.Corrected != `Скажи "привет мир"` || len(prefRes.Corrections) != 2 {
		t.Fatalf("Check(%q) = (%q, %d corrections), want 2 corrections", prefText, prefRes.Corrected, len(prefRes.Corrections))
	}
	c0, c1 := prefRes.Corrections[0], prefRes.Corrections[1]
	if c0.Word != "ghbdtn" || c0.Corrected != "привет" || prefText[c0.ByteStart:c0.ByteEnd] != "ghbdtn" || c0.Pos != 7 || c0.Len != 6 {
		t.Errorf("unexpected c0: %+v (slice=%q)", c0, prefText[c0.ByteStart:c0.ByteEnd])
	}
	if c1.Word != "vbh" || c1.Corrected != "мир" || prefText[c1.ByteStart:c1.ByteEnd] != "vbh" || c1.Pos != 14 || c1.Len != 3 {
		t.Errorf("unexpected c1: %+v (slice=%q)", c1, prefText[c1.ByteStart:c1.ByteEnd])
	}

	// 3. Clause-level Latin-phrase guard & controls (left anchor, mirror right anchor, boundaries, options).
	latinGuardCases := []struct {
		name string
		in   string
		want string
	}{
		{"logitech_mx_keys_s", "logitech mx keys s", "logitech mx keys s"},
		{"mirror_keys_mx_logitech", "keys mx logitech", "keys mx logitech"},
		{"mirror_keys_mx_logitech_comma", "keys mx logitech,", "keys mx logitech,"},
		{"mirror_keys_logitech_dot", "keys logitech.", "keys logitech."},
		{"mirror_keys_shiseido_dot", "keys shiseido.", "keys shiseido."},
		{"mid_comma_breaks_right_run", "keys mx, logitech", "луны mx, logitech"},
		{"short_tokens_only_no_anchor", "mx keys s", "mx луны s"},
		{"mixed_iphone_telefon", "купить iphone ntktajy", "купить iphone телефон"},
		{"mixed_samsung_chehol", "samsung xt[jk", "samsung чехол"},
		{"mixed_asus_kupit", "asus regbnm", "asus купить"},
		{"sentence_boundary_no_leak", "logitech. keys", "logitech. луны"},
		{"newline_boundary_no_leak", "logitech\nkeys", "logitech\nлуны"},
		{"light_effect_key_dot", "Light Effect Key.", "Light Effect Key."},
		{"comma_breaks_latin_run", "logitech, keys", "logitech, луны"},
	}
	for _, tc := range latinGuardCases {
		if got := eng.Fix(tc.in); got != tc.want {
			t.Errorf("Safe Fix[%s](%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
		if got := eng.FixLayout(tc.in); got != tc.want {
			t.Errorf("Safe FixLayout[%s](%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
	// Options controls: ByWords disables cross-token Latin-phrase guard; IgnoreLatin / DisableLayout suppress layout.
	if got := eng.CheckWithOptions("logitech mx keys s", Options{ByWords: true}).Corrected; got != "logitech mx луны s" {
		t.Errorf("ByWords Fix(logitech mx keys s) = %q, want %q", got, "logitech mx луны s")
	}
	if got := eng.CheckWithOptions("logitech mx keys s", Options{IgnoreLatin: true}).Corrected; got != "logitech mx keys s" {
		t.Errorf("IgnoreLatin Fix = %q, want unchanged", got)
	}
	if got := eng.CheckWithOptions("ghbdtn vbh", Options{DisableLayout: true}).Corrected; got != "ghbdtn vbh" {
		t.Errorf("DisableLayout Fix = %q, want unchanged", got)
	}

	// 4. Minimal synthetic model contrast: 4-letter English-plausible token targeting valid_words-only vs unigrams.
	miniValidOnly := NewWithUnigrams(map[string]uint32{"привет": 5000}, []string{"тука"})
	if got := miniValidOnly.FixLayout("nerf"); got != "nerf" {
		t.Errorf("miniValidOnly FixLayout(nerf) = %q, want nerf (freq=0 valid_words only)", got)
	}
	miniInUnigrams := NewWithUnigrams(map[string]uint32{"тука": 5000}, nil)
	if got := miniInUnigrams.FixLayout("nerf"); got != "тука" {
		t.Errorf("miniInUnigrams FixLayout(nerf) = %q, want тука (present in unigrams)", got)
	}

	// 5. Audited Layer-2 dictionary paradigms + declinable NOUN,Abbr + rulemma 2026.12.9 sync.
	preserveDictBoth := []struct {
		name string
		in   string
	}{
		{"vuzov_headline", "Сектор вузов Англии потеряет миллиард"},
		{"declinable_abbrs", "вуза вузы вузах загсов гостов госту мида омона мхата гитиса санпина снипов"},
		{"bertsy", "берцы мужские зимние"},
		{"krabiki", "крабики для волос матовые"},
		{"stant", "велосипед стант для трюков"},
		{"bando", "бандо купальник женский"},
		{"topping", "bombbar топпинг без сахара"},
		{"toping_norm", "шоколадный топинг для мороженого"},
		{"kubik_rubika", "кубик рубика 3x3"},
		{"vtirka", "втирка для ногтей жемчужная"},
		{"multimeter", "кейс для мультиметра цифровой"},
		{"biled", "билед линзы h4"},
		{"kodit", "люблю кодить на Go и покодить вечером"},
		{"botanicheski", "ботанически это ягода"},
		{"prime", "прайм подписка и прайм-тайм"},
		{"reshaly", "Сколько стоят «решалы» из интернета"},
		{"product_mgr", "опытный продакт и роль продакта в команде"},
		{"voice_msg", "альгинатная маска войс и записать войс"},
		{"mask_start", "Маск оказался богаче"},
		{"mask_mid", "Илон Маск объявил запуск"},
		{"mask_quoted", "Интервью «Маск» вышло вчера"},
		{"mask_lower", "маск"},
		{"merts_start", "Мерцу и коллегам предложили встречу"},
		{"merts_mid", "Фридрих Мерц выступил с речью"},
		{"merts_lower", "мерц и мерцу"},
		{"review_regression", "отправить код на ревью"},
		{"rulemma_2026_12_9", "бэушный ноутбук, йогуртовый десерт и легкосплавный диск"},
	}
	for _, tc := range preserveDictBoth {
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

	wantInVocab := []string{
		"вузов", "вуза", "вузы", "вузах", "загсов", "гостов", "госту", "мида", "омона", "санпина", "снипов",
		"берцы", "крабики", "стант", "бандо", "топпинг", "топинг", "рубика", "втирка",
		"мультиметр", "мультиметра", "билед", "кодить", "ботанически", "прайм", "решалы",
		"продакт", "продакта", "войс", "маск", "мерц", "мерцу",
		"бэушный", "йогуртовый", "легкосплавный",
	}
	for _, w := range wantInVocab {
		if !eng.InVocab(w) {
			t.Errorf("InVocab(%q) = false, want true in model 2026.12.7", w)
		}
	}

	// Open Core boundary: custom brand-like token (synthetic example) stays out of public vocab and is protected via WithWhitelist.
	if eng.InVocab("нордекс") {
		t.Errorf("InVocab(нордекс) = true, want false (custom brand belongs to external WithWhitelist)")
	}
	wlEng := eng.WithWhitelist("нордекс")
	brandQuery := "корм для питомцев сухой нордекс"
	if got := wlEng.Fix(brandQuery); got != brandQuery {
		t.Errorf("WithWhitelist(нордекс).Fix(%q) = %q, want unchanged", brandQuery, got)
	}

	// Positive typo controls: unchanged sentence-start & long multi-typo recovery.
	mustFixControls := []struct {
		in   string
		want string
	}{
		{"Првиет, мир!", "Привет, мир!"},
		{"синхрафазатрон", "синхрофазотрон"},
		{"манитор", "монитор"},
		{"дошклников", "дошкольников"},
	}
	for _, tc := range mustFixControls {
		if got := eng.Fix(tc.in); got != tc.want {
			t.Errorf("Safe Fix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
