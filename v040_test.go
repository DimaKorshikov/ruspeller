package ruspell

import "testing"

func TestV040UnicodeNonBreakingHyphenAndQuotedProperTitles(t *testing.T) {
	eng := loadProductionModelOrFail(t)

	safeCases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "non_breaking_hyphen_u2011_preserved",
			in:   "Отдел «Северо\u2011Западный филиал» опубликовал сводку за месяц",
			want: "Отдел «Северо\u2011Западный филиал» опубликовал сводку за месяц",
		},
		{
			name: "quoted_single_title_cultivar",
			in:   "Новый сорт декоративной ели «Сильварис» высадили в ботаническом саду",
			want: "Новый сорт декоративной ели «Сильварис» высадили в ботаническом саду",
		},
		{
			name: "quoted_single_title_after_colon",
			in:   "Название стенда на выставке: «Алтима» в павильоне",
			want: "Название стенда на выставке: «Алтима» в павильоне",
		},
		{
			name: "quoted_single_title_festival",
			in:   "Программа летнего форума «Нарвита» откроется в субботу",
			want: "Программа летнего форума «Нарвита» откроется в субботу",
		},
		{
			name: "dash_preceded_proper_toponym",
			in:   "Ремонт магистрали Сосново – Луговое завершится до конца недели",
			want: "Ремонт магистрали Сосново – Луговое завершится до конца недели",
		},
		{
			name: "quoted_multiword_sentence_typo_still_fixed",
			in:   "«Првиет, мир!» — ответил оператор",
			want: "«Привет, мир!» — ответил оператор",
		},
		{
			name: "direct_speech_after_colon_typo_fixed",
			in:   "Он сказал: «Првиет, мир!» и закрыл окно",
			want: "Он сказал: «Привет, мир!» и закрыл окно",
		},
	}

	for _, tc := range safeCases {
		t.Run(tc.name, func(t *testing.T) {
			got := eng.Fix(tc.in)
			if got != tc.want {
				t.Errorf("Fix(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestV040LayoutAllCapsPunctMixedScriptAndShortLatinAcronyms(t *testing.T) {
	eng := loadProductionModelOrFail(t)

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "allcaps_internal_comma_nabor",
			in:   "YF,JH Vfkbyf",
			want: "НАБОР Малина",
		},
		{
			name: "allcaps_internal_comma_obuv",
			in:   "J,EDM Ljv",
			want: "ОБУВЬ Дом",
		},
		{
			name: "latin_brand_plus_allcaps_layout_punct",
			in:   "Bosch YF,JH",
			want: "Bosch НАБОР",
		},
		{
			name: "mixed_script_midword_layout_switch",
			in:   "Подарjxysq rjvgktrn",
			want: "Подарочный комплект",
		},
		{
			name: "mixed_script_preserves_yo",
			in:   "Украсили ёлочrfvb площадь",
			want: "Украсили ёлочками площадь",
		},
		{
			name: "mixed_script_with_internal_qwerty_comma",
			in:   "Быстрая обhf,jnrf данных",
			want: "Быстрая обработка данных",
		},
		{
			name: "mixed_script_inside_straight_double_quotes",
			in:   `"обhf,jnrf"`,
			want: `"обработка"`,
		},
		{
			name: "mixed_script_inside_straight_quotes_and_guillemets",
			in:   `Термин "обhf,jnrf", и «обhf,jnrf» в одном тексте`,
			want: `Термин "обработка", и «обработка» в одном тексте`,
		},
		{
			name: "real_comma_between_cyrillic_and_latin_preserved",
			in:   "привет,world и world,привет",
			want: "привет,world и world,привет",
		},
		{
			name: "latin_dot_initials_protected",
			in:   "Врач C.H. Смит и метка B.C. плюс P.S. и e.g. пример",
			want: "Врач C.H. Смит и метка B.C. плюс P.S. и e.g. пример",
		},
		{
			name: "latin_dot_initials_with_trailing_comma_and_colon_protected",
			in:   "Врач C.H., профессор и пометка C.H.: итог",
			want: "Врач C.H., профессор и пометка C.H.: итог",
		},
		{
			name: "short_latin_acronym_gtx_protected",
			in:   "карта gtx 1080 8gb",
			want: "карта gtx 1080 8gb",
		},
		{
			name: "short_latin_acronym_ctr_protected",
			in:   "запчасть марки ctr",
			want: "запчасть марки ctr",
		},
		{
			name: "short_allcaps_english_acronyms_protected",
			in:   "Заказ из KFC и обзор BBC по стандарту DST",
			want: "Заказ из KFC и обзор BBC по стандарту DST",
		},
		{
			name: "short_genuine_en_to_ru_words_still_fixed",
			in:   "ghbdtn vbh rfr ltkf",
			want: "привет мир как дела",
		},
		{
			name: "mixed_script_with_digits_protected",
			in:   "Модуль связи A9NFC",
			want: "Модуль связи A9NFC",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := eng.Fix(tc.in)
			if got != tc.want {
				t.Errorf("Fix(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestV040VowellessAbbrevsCompoundsAndSafeD2Guard(t *testing.T) {
	eng := loadProductionModelOrFail(t)

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "vowelless_cyrillic_abbrevs_protected",
			in:   "профиль пвх, плита дсп и мдф, станок чпу, узел гбц, ремень грм",
			want: "профиль пвх, плита дсп и мдф, станок чпу, узел гбц, ремень грм",
		},
		{
			name: "numeral_compounds_not_split",
			in:   "двухместный диван, трехместная лодка и четырехместные палатки",
			want: "двухместный диван, трехместная лодка и четырехместные палатки",
		},
		{
			name: "productive_o_e_compounds_not_split",
			in:   "маслостанция промышленная и солнцезащита летняя",
			want: "маслостанция промышленная и солнцезащита летняя",
		},
		{
			name: "glued_dlya_preposition_split",
			in:   "полка дляхранения и шланг длядавления",
			want: "полка для хранения и шланг для давления",
		},
		{
			name: "common_participle_typo_fixed",
			in:   "лента самоклеющаяся малярная",
			want: "лента самоклеящаяся малярная",
		},
		{
			name: "double_letter_and_hard_sign_typos",
			in:   "во времмя поездки не смог обьяснить маршрут",
			want: "во время поездки не смог объяснить маршрут",
		},
		{
			name: "safe_6char_d2_unknown_names_protected",
			in:   "бренд вестон и серия савита",
			want: "бренд вестон и серия савита",
		},
		{
			name: "modern_rulemma_v050_lexicon_protected",
			in:   "рейлинг настенный, падел, орегано, блэкаут и кофемашина",
			want: "рейлинг настенный, падел, орегано, блэкаут и кофемашина",
		},
		{
			name: "standalone_allcaps_short_brand_not_split",
			in:   "СЕВЕРМАКС 5000",
			want: "СЕВЕРМАКС 5000",
		},
		{
			name: "allcaps_long_glued_and_bigram_still_split",
			in:   "КУПИТЬТЕЛЕФОН И НЕЗНАЮ",
			want: "КУПИТЬ ТЕЛЕФОН И НЕ ЗНАЮ",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := eng.FixWithOptions(tc.in, Options{Profile: ProfileSafe})
			if got != tc.want {
				t.Errorf("FixSafe(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
