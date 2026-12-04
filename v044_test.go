package ruspell

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
	"time"
)

// TestV044FieldFeedbackZeroHarm verifies all field feedback tickets closed in v0.4.4:
//  1. Single-pass O(N) HTML/XML tags (<span class="x">, <a id="ghbdtn">, <span>, </span>,
//     <br>, <br/>, <tr><td>, <!-- ... -->, <!DOCTYPE html>, <custom>) and entities (&nbsp;,
//     &lt;, &mdash;, &#160;, &#xA0;) are preserved while inner/adjacent text and layout are fixed.
//  2. Trailing sentence punctuation on English/Latin words (Light Effect Key., Key., Next., Fit.,
//     Light Effect Rey.) and 4-letter vowelless tech tokens (nbsp, Tctl, Ctrl, Nvme, Fctl) are
//     protected without breaking genuine wrong layout (<fyr, <jkmit, YT<J, ОБHF<JNRF, k.,k., pyf.).
//  3. Single uppercase Cyrillic designation letters (типа Б или, пункта Б или В, Б или В,
//     ТИПА Б ИЛИ, размер от S до М, РАЗМЕР ОТ S ДО М, до М, за Л) never merge 2->1.
//  4. Long-word 2-letter omissions including 'ь'/'ъ' (дошклников -> дошкольников) are fixed
//     in both ProfileSafe and ProfileBalanced without hurting Zero-Harm precision.
//  5. Model 2026.12.4 (rulemma v0.6.2 sync + небыстро/негладко/неслабо, ревью/код-ревью,
//     секонд/секонде/секонд-хенд, моро) protects valid words in both profiles with InVocab == true.
func TestV044FieldFeedbackZeroHarm(t *testing.T) {
	eng, err := Load("model")
	if err != nil {
		t.Fatalf("Load(model): %v", err)
	}
	bal := eng.WithOptions(Options{Profile: ProfileBalanced})
	thin := New()

	// 1. Must remain completely untouched in Safe, Balanced, AND FixLayout (loaded model)
	preserveAll := []struct {
		name string
		in   string
	}{
		// HTML/XML tags & math/URL boundaries (#482)
		{"html_open_span_attr", `<span class="x">Билайн</span>`},
		{"html_bare_open_span", `<span`},
		{"html_span_pair", `<span>текст</span>`},
		{"html_bare_br", `<br`},
		{"html_br_tag", `<br>`},
		{"html_br_selfclose", `<br/>`},
		{"html_table_cells", `<tr><td>текст</td></tr>`},
		{"html_div_attr", `<div class="card">заголовок</div>`},
		{"html_comment", `<!-- служебный комментарий -->`},
		{"html_comment_unclosed", `<!-- ghbdtn`},
		{"xml_cdata_protected", `<![CDATA[ghbdtn]]>`},
		{"xml_doctype_custom_entity", `<!DOCTYPE SKU [<!ENTITY ghbdtn "hello">]><SKU>&ghbdtn;</SKU>`},
		{"xml_doctype_single_char_entity", `<!DOCTYPE SKU [<!ENTITY x "hello">]><SKU>&x;</SKU>`},
		{"xml_doctype_long_unicode_entity", `<!DOCTYPE SKU [<!ENTITY _моя_сущность_длиннее_32_символов "hello">]><SKU>&_моя_сущность_длиннее_32_символов;</SKU>`},
		{"xml_doctype_ogham_space_entity", "<!DOCTYPE SKU [<!ENTITY ghbdtn\u1680vbh \"hello\">]><SKU>abc&ghbdtn\u1680vbh;</SKU>"},
		{"xml_unclosed_dtd_preserves_pi", `<!oops[ <?pi ghbdtn ?> <?broken ]>`},
		{"xml_unclosed_dtd_preserves_comment", `<!oops[ <!-- ghbdtn --> <!-- broken ]>`},
		{"html_doctype", `<!DOCTYPE html>`},
		{"html_custom_tag", `<custom>текст</custom>`},
		{"html_custom_open", `<mywidget id="1">текст</mywidget>`},
		{"html_custom_bool_attr", `<x-widget hidden>текст</x-widget>`},
		{"html_nbsp_bool_attr", "<input data-x\u00a0ghbdtn>"},
		{"html_five_bool_attrs", `<video controls autoplay loop muted playsinline>`},
		{"html_long_custom_tag_bool_attr", `<x-catalog-product-recommendation-card ghbdtn>`},
		{"html_dot_custom_tag_bool_attr", `<x-item.v2 ghbdtn>`},
		{"html_emoji_pcen_custom_tag", `<x-😀 ghbdtn>`},
		{"math_a_lt_b", `a<b`},
		{"math_x_lt_5", `x < 5`},
		{"url_with_amp_entity", `https://example.com/?a=1&amp;b=2`},
		{"url_dash_in_path_with_query_amp", `https://example.com/Москва—ghbdtn?a=1&b=2`},
		{"url_guillemets_in_path_with_query_amp", `https://example.com/«Москва»/ghbdtn?a=1&b=2`},
		{"url_unknown_amp_semicolon_param", `https://example.com/search?flags=a&unused;ghbdtn`},
		{"url_prefix_entity_semicolon_param", `https://example.com/search?flags=a&notused;ghbdtn`},
		{"url_markdown_unknown_entity_param", `[ссылка](https://example.com/search?flags=a&unused;ghbdtn)`},
		{"url_markdown_prefix_entity_param", `[ссылка](https://example.com/search?flags=a&notused;ghbdtn)`},
		{"url_markdown_schemeless_entity_param", `[ссылка](example.com/search?flags=a&unused;ghbdtn)`},
		{"url_markdown_angle_unknown_entity", `[label](<https://example.com/search?flags=a&unused;ghbdtn>)`},
		{"url_markdown_nbsp_inside_dest", `[x](https://a.ru/?x=a&nbsp;ghbdtn)`},
		{"url_markdown_relative_parent", `[x](../ghbdtn)`},
		{"url_markdown_relative_dot", `[x](./ghbdtn/vbh)`},
		{"url_markdown_relative_root", `[x](/api/ghbdtn)`},
		{"url_markdown_anchor", `[x](#ghbdtn)`},
		{"url_markdown_relative_dir", `[x](docs/ghbdtn)`},
		{"url_markdown_cyrillic_path_query", `[Файл](архив/отчет.pdf?автор=ghbdtn)`},
		{"url_markdown_cyrillic_filename_typo", `[Файл](отчот.pdf)`},
		{"url_markdown_cyrillic_filename_empty_hash", `[Файл](отчот.pdf#)`},
		{"url_markdown_cyrillic_filename_empty_query", `[Файл](отчот.pdf?)`},
		{"url_markdown_cyrillic_trailing_slash_dir", `[Файл](отчот/)`},
		{"url_markdown_cyrillic_empty_hash", `[Файл](отчот#)`},
		{"url_markdown_cyrillic_relative_path", `[Раздел](архив/отчот)`},
		{"url_markdown_cyrillic_page_query", `[Ссылка](страница?автор=ghbdtn)`},
		{"url_markdown_cyrillic_angle_file", `[Файл](<архив/мой отчот.pdf>)`},
		{"url_markdown_balanced_parens", `[x](https://en.wikipedia.org/wiki/Foo_(ghbdtn))`},
		{"url_angle_autolink_unknown_entity", `<https://example.com/search?flags=a&unused;ghbdtn>`},
		{"url_angle_autolink_mailto", `<mailto:ghbdtn@example.com>`},
		{"email_angle_autolink", `<ghbdtn@example.com>`},
		{"email_eq_www_local_part", `ghbdtn=www.foo@example.com`},
		{"email_eq_www_local_part_wrapped", `(ghbdtn=www.foo@example.com).`},
		{"url_delimited_eq_entity_param", `url=https://example.com/search?flags=a&unused;ghbdtn`},
		{"url_delimited_eq_bare_domain_entity", `текст=example.com/?a=1&unused;ghbdtn`},
		{"url_delimited_eq_scheme_no_amp", `url=https://example.com/ghbdtn`},
		{"url_nested_archive_entity_param", `https://web.archive.org/web/https://example.com/search?flags=a&unused;ghbdtn`},
		{"url_quoted_with_amp_layout", `«https://example.com/?a=1&amp;ghbdtn»`},
		{"url_schemeless_with_amp_layout", `example.com/?x=1&amp;ghbdtn`},
		{"url_after_nbsp_with_amp_layout", `слово&nbsp;https://example.com/?a=1&amp;ghbdtn`},
		{"url_after_nbsp_dash_with_amp_layout", `слово&nbsp;—https://example.com/?a=1&amp;ghbdtn`},
		{"url_unpaired_quote_with_amp_layout", `"https://example.com/?a=1&amp;ghbdtn`},
		{"email_quoted_local_layout", `"ghbdtn"@example.com`},
		{"email_quoted_local_dot", `"ghbdtn"@example.com.`},
		{"email_quoted_local_with_space", `"ghbdtn vbh"@example.com`},
		{"email_quoted_local_with_fws_crlf", "\"ghbdtn\r\n vbh\"@example.com"},
		{"email_quoted_local_with_space_guillemets", `«"ghbdtn vbh"@example.com»`},
		{"email_quoted_local_ipv4_literal", `"ghbdtn vbh"@[192.0.2.1]`},
		{"email_quoted_local_ipv4_literal_fws", `"ghbdtn vbh"@[ 192.0.2.1 ]`},
		{"email_quoted_local_ipv4_literal_crlf", "\"ghbdtn vbh\"@[\r\n 192.0.2.1 ]"},
		{"email_quoted_local_ipv6_literal", `"ghbdtn vbh"@[IPv6:2001:db8::1]`},
		{"email_unquoted_ipv4_literal", `user@[192.0.2.1]`},
		{"email_unquoted_ipv4_literal_fws", `ghbdtn@[ 192.0.2.1 ]`},
		{"email_unquoted_ipv4_literal_crlf", "ghbdtn@[\r\n 192.0.2.1 ]"},
		// HTML entities & 4-letter vowelless tech tokens (#472)
		{"entity_nbsp_glued", `Женщины&nbsp;Павла Филонова.`},
		{"entity_nbsp_bare", `&nbsp;`},
		{"entity_lt_span", `&lt;span`},
		{"entity_lt_br_gt", `&lt;br&gt;`},
		{"entity_mdash_glued", `Цена&mdash;1000`},
		{"entity_quotes", `&laquo;текст&raquo; и &quot;цитата&quot;`},
		{"entity_numeric_dec", `слово&#160;рядом`},
		{"entity_numeric_hex", `слово&#xA0;рядом`},
		{"tech_bare_nbsp", `nbsp`},
		{"tech_tctl", `Tctl`},
		{"tech_ctrl", `Ctrl`},
		{"tech_html", `Html`},
		{"tech_nvme", `Nvme`},
		{"tech_grpc", `Grpc`},
		{"tech_xlsx", `Xlsx`},
		{"tech_unknown_4_vowelless", `Fctl`},
		// Trailing punctuation on Latin words & Latin phrases (#208.1)
		{"latin_phrase_key_dot", `Light Effect Key.`},
		{"latin_phrase_ctx", `Нажмите кнопку, названную в руководстве Light Effect Key. После этого подсветка включится.`},
		{"latin_key_dot_upper", `Key.`},
		{"latin_key_dot_lower", `key.`},
		{"latin_next_dot", `Next.`},
		{"latin_fit_dot", `Fit.`},
		{"latin_unknown_after_latin", `Light Effect Rey.`},
		{"latin_unknown_xyz_after_latin", `Press Mode Xyz.`},
		// Single uppercase Cyrillic designation letters (#208.2)
		{"merge_tipa_B_ili", `типа Б или`},
		{"merge_vitamin_B_ili_V", `витамин Б или В`},
		{"merge_punkta_B_ili_V", `пункта Б или В`},
		{"merge_zal_B_ili_V", `выход в зал Б или В`},
		{"merge_sent_start_B_ili", `Б или В`},
		{"merge_allcaps_tipa_B_ili", `ТИПА Б ИЛИ`},
		{"merge_allcaps_size_S_do_M", `РАЗМЕР ОТ S ДО М`},
		{"merge_size_S_do_M", `размер от S до М`},
		{"merge_do_M", `до М`},
		{"merge_za_L", `за Л`},
		{"merge_to_M", `то М`},
		{"merge_ko_T", `ко Т`},
		{"merge_na_Sh", `на Ш`},
		{"merge_po_D", `по Д`},
		// Solid ne- adverbs & modern editorial loanwords (#208.3, #208.4)
		{"ne_nebystro", `небыстро`},
		{"ne_nebystro_ctx", `процесс идет небыстро`},
		{"ne_negladko", `негладко`},
		{"ne_neslabo", `неслабо`},
		{"modern_review", `ревью`},
		{"modern_review_ctx", `сделать ревью кода`},
		{"modern_reviewer", `ревьюер`},
		{"modern_code_review", `код-ревью`},
		{"modern_previewshka", `превьюшка`},
		{"modern_viewer", `вьювер`},
		// Everyday noun "секонд" (#530) & encyclopedic surname "Моро" (#503)
		{"sekond_loct", `секонде`},
		{"sekond_ctx", `одевается в секонде и экономит`},
		{"sekond_pl", `секонды`},
		{"sekond_hend", `секонд-хенде`},
		{"moro_surname", `моро`},
		{"moro_textbook_ctx", `учебник математики 3 класс моро в 2 частях`},
		// rulemma v0.6.2 (2026.12.4) lexicon sync spot checks
		{"v062_darkstor", `даркстор`},
		{"v062_ventzazor", `вентзазор`},
		{"v062_rassinhron", `рассинхронизация`},
		{"v062_striming", `стриминговый`},
		{"v062_predzapolnen", `предзаполнен`},
		{"v062_predzapolnenny", `предзаполненный`},
		{"v062_dongl", `донгл`},
		{"v062_dushnila", `душнила`},
	}

	for _, tc := range preserveAll {
		t.Run("safe_"+tc.name, func(t *testing.T) {
			if got := eng.Fix(tc.in); got != tc.in {
				t.Errorf("Safe Fix(%q) = %q, want unchanged", tc.in, got)
			}
		})
		t.Run("balanced_"+tc.name, func(t *testing.T) {
			if got := bal.Fix(tc.in); got != tc.in {
				t.Errorf("Balanced Fix(%q) = %q, want unchanged", tc.in, got)
			}
		})
		t.Run("layout_"+tc.name, func(t *testing.T) {
			if got := eng.FixLayout(tc.in); got != tc.in {
				t.Errorf("FixLayout(%q) = %q, want unchanged", tc.in, got)
			}
		})
	}

	// 2. Layout-only (no model / WASM thin) MUST protect HTML tags, attributes, entities, Key./Next./Fit.,
	//    nbsp/Tctl/Ctrl AND preserve genuine wrong-layout controls with '<' and HTML boundaries!
	for _, s := range []string{
		`<span class="x">Билайн</span>`, `<a id="ghbdtn">текст</a>`, `<span`, `<span>`, `<br`, `<br/>`,
		`Женщины&nbsp;Павла Филонова.`, `&nbsp;`, `nbsp`, `Tctl`, `Ctrl`, `Nvme`,
		`Light Effect Key.`, `Key.`, `Next.`, `Fit.`,
		`«https://example.com/?a=1&amp;ghbdtn»`, `example.com/?x=1&amp;ghbdtn`, `<!-- ghbdtn`,
	} {
		if got := thin.FixLayout(s); got != s {
			t.Errorf("thin FixLayout(%q) = %q, want unchanged", s, got)
		}
	}
	for _, tc := range []struct{ in, want string }{
		{`<fyr`, `Банк`},
		{`<jkmit`, `Больше`},
		{`ghbdtn<br>vbh`, `привет<br>мир`},
		{`</span>ghbdtn`, `</span>привет`},
		{`<span>pyf.</span>`, `<span>знаю</span>`},
		{`<a id="ghbdtn">vbh</a>`, `<a id="ghbdtn">мир</a>`},
		{`<div title=текст id="ghbdtn">vbh</div>`, `<div title=текст id="ghbdtn">мир</div>`},
		{`<x-widget hidden id="ghbdtn">vbh</x-widget>`, `<x-widget hidden id="ghbdtn">мир</x-widget>`},
		{`<a title="open <b id=ghbdtn>vbh</b>`, `<a title="open <b id=ghbdtn>мир</b>`},
		{`<!-- ok --> ghbdtn`, `<!-- ok --> привет`},
	} {
		if got := thin.Fix(tc.in); got != tc.want {
			t.Errorf("thin Fix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Whitelisted Latin token with trailing period must never convert via '.'->'ю'
	wlEng := eng.WithWhitelist("rey")
	if got := wlEng.FixLayout("Rey."); got != "Rey." {
		t.Errorf("whitelisted FixLayout(%q) = %q, want unchanged", "Rey.", got)
	}

	// 3. InVocab checks for new v0.4.4 / model 2026.12.4 lexicon
	for _, w := range []string{
		"небыстро", "негладко", "неслабо", "ревью", "ревьюер", "код-ревью",
		"превьюшка", "вьювер", "секонд", "секонде", "секонды", "секонд-хенд", "моро",
		"даркстор", "вентзазор", "рассинхронизация",
		"стриминговый", "предзаполненный", "предзаполнен", "донгл", "душнила",
	} {
		if !eng.InVocab(w) {
			t.Errorf("InVocab(%q) = false, want true", w)
		}
	}

	// 4. Positive controls: inner/adjacent text around HTML/entities, genuine wrong layout,
	//    genuine broken merges, and genuine typos MUST still be repaired!
	positiveCases := []struct {
		name string
		in   string
		want string
	}{
		{"html_inner_typo", `<span>могозин</span>`, `<span>магазин</span>`},
		{"html_attr_inner_typo", `<span class="x">аккамулятор</span>`, `<span class="x">аккумулятор</span>`},
		{"html_attr_protected_layout", `<a id="ghbdtn">могозин</a>`, `<a id="ghbdtn">магазин</a>`},
		{"html_utf8_unquoted_attr", `<div title=текст id="ghbdtn">могозин</div>`, `<div title=текст id="ghbdtn">магазин</div>`},
		{"html_utf8_attr_name", `<div data-имя="x" id="ghbdtn">vbh</div>`, `<div data-имя="x" id="ghbdtn">мир</div>`},
		{"html_vue_at_attr_name", `<button @click="go" id="ghbdtn">vbh</button>`, `<button @click="go" id="ghbdtn">мир</button>`},
		{"html_nfd_combining_attr_name", "<div data-и\u0306мя=\"x\" id=\"ghbdtn\">vbh</div>", "<div data-и\u0306мя=\"x\" id=\"ghbdtn\">мир</div>"},
		{"html_nbsp_attr_name", "<div data-a\u00a0b=\"x\" id=\"ghbdtn\">vbh</div>", "<div data-a\u00a0b=\"x\" id=\"ghbdtn\">мир</div>"},
		{"html_svg_g_bool_attr", `<svg><g data-ghbdtn>ghbdtn</g></svg>`, `<svg><g data-ghbdtn>привет</g></svg>`},
		{"xml_cyrillic_tag_attr", `<поле id="ghbdtn">ghbdtn</поле>`, `<поле id="ghbdtn">привет</поле>`},
		{"xml_cyrillic_tag_upper", `<ПОЛЕ>ghbdtn</ПОЛЕ>`, `<ПОЛЕ>привет</ПОЛЕ>`},
		{"xml_namestart_symbol_tag", `<℮ id="ghbdtn">ghbdtn</℮>`, `<℮ id="ghbdtn">привет</℮>`},
		{"xml_upper_sku_tag", `<SKU>ghbdtn</SKU>`, `<SKU>привет</SKU>`},
		{"xml_upper_id_tag", `<ID>ghbdtn</ID>`, `<ID>привет</ID>`},
		{"xml_upper_url_tag", `<URL>ghbdtn</URL>`, `<URL>привет</URL>`},
		{"xml_doctype_custom_entity_with_text", `<!DOCTYPE ghbdtn [<!ENTITY vbh "hello"> <!-- ghbdtn --> <?pi ghbdtn?> <!ENTITY rb "]">] ><ghbdtn>&vbh; &rb; ghbdtn</ghbdtn>`, `<!DOCTYPE ghbdtn [<!ENTITY vbh "hello"> <!-- ghbdtn --> <?pi ghbdtn?> <!ENTITY rb "]">] ><ghbdtn>&vbh; &rb; привет</ghbdtn>`},
		{"xml_custom_entity_glued_layout", `<SKU>ghbdtn&ghbdtn;vbh</SKU>`, `<SKU>привет&ghbdtn;мир</SKU>`},
		{"xml_ogham_space_entity_glued_layout", "<SKU>ghbdtn&ghbdtn\u1680vbh;vbh</SKU>", "<SKU>привет&ghbdtn\u1680vbh;мир</SKU>"},
		{"markdown_link_fixes_label_keeps_url", `[могозин](https://example.com/search?flags=a&unused;ghbdtn)`, `[магазин](https://example.com/search?flags=a&unused;ghbdtn)`},
		{"markdown_angle_link_fixes_label", `[могозин](<https://example.com/search?flags=a&unused;ghbdtn>)`, `[магазин](<https://example.com/search?flags=a&unused;ghbdtn>)`},
		{"markdown_link_glued_after_close", `[label](https://example.com/a)ghbdtn`, `[label](https://example.com/a)привет`},
		{"markdown_angle_link_glued_after_close", `[label](<https://example.com/a>)ghbdtn`, `[label](<https://example.com/a>)привет`},
		{"markdown_two_adjacent_links", `[x](https://a.ru/a)[могозин](https://b.ru)`, `[x](https://a.ru/a)[магазин](https://b.ru)`},
		{"markdown_nested_image_badge", `[![могозин](https://img.ru/a.png)](https://target.ru/?x=a&unused;ghbdtn)`, `[![магазин](https://img.ru/a.png)](https://target.ru/?x=a&unused;ghbdtn)`},
		{"markdown_link_title_still_fixed", `[могозин](https://a.ru "ghbdtn")`, `[магазин](https://a.ru "привет")`},
		{"non_link_brackets_parens_typo", `[слово](могозин)`, `[слово](магазин)`},
		{"non_link_brackets_parens_question_typo", `[слово](могозин?)`, `[слово](магазин?)`},
		{"non_link_brackets_parens_layout", `[слово](ghbdtn vbh)`, `[слово](привет мир)`},
		{"angle_autolink_glued_after_close", `<https://example.com/a>ghbdtn`, `<https://example.com/a>привет`},
		{"angle_email_glued_after_close", `<ghbdtn@example.com>vbh`, `<ghbdtn@example.com>мир`},
		{"delimited_eq_bare_domain_fixes_prefix", `могозин=example.com/?a=1&unused;ghbdtn`, `магазин=example.com/?a=1&unused;ghbdtn`},
		{"delimited_eq_bare_domain_nbsp_tail", `текст=example.com/?a=1&nbsp;ghbdtn`, `текст=example.com/?a=1&nbsp;привет`},
		{"html_custom_bool_and_attr", `<x-widget hidden id="ghbdtn">могозин</x-widget>`, `<x-widget hidden id="ghbdtn">магазин</x-widget>`},
		{"html_unclosed_quote_then_valid_tag", `<a title="open <b id=ghbdtn>vbh</b>`, `<a title="open <b id=ghbdtn>мир</b>`},
		{"html_div_quoted_inner_tag_no_gt", `<div title="x <b id=ghbdtn>vbh</b>"`, `<div title="x <b id=ghbdtn>мир</b>"`},
		{"html_closed_comment_then_layout", `<!-- ok --> ghbdtn`, `<!-- ok --> привет`},
		{"html_br_between_layout", `ghbdtn<br>vbh`, `привет<br>мир`},
		{"html_closing_before_layout", `</span>ghbdtn`, `</span>привет`},
		{"html_inner_trailing_dot_layout", `<span>pyf.</span>`, `<span>знаю</span>`},
		{"html_inner_layout", `<span>ghbdtn</span>`, `<span>привет</span>`},
		{"entity_adjacent_typo", `могозин&nbsp;павла`, `магазин&nbsp;павла`},
		{"entity_between_layout", `ghbdtn&nbsp;vbh`, `привет&nbsp;мир`},
		{"entity_after_email", `user@example.com&nbsp;ghbdtn`, `user@example.com&nbsp;привет`},
		{"entity_before_email", `ghbdtn&nbsp;user@example.com`, `привет&nbsp;user@example.com`},
		{"entity_after_quoted_url", `слово&nbsp;«https://example.com/?a=1&amp;x»&nbsp;ghbdtn`, `слово&nbsp;«https://example.com/?a=1&amp;x»&nbsp;привет`},
		{"entity_after_chunkstart_quoted_url", `«https://example.com/?a=1&amp;x»&nbsp;ghbdtn`, `«https://example.com/?a=1&amp;x»&nbsp;привет`},
		{"entity_nLt_after_url", `https://example.com/a&nLt;ghbdtn`, `https://example.com/a&nLt;привет`},
		{"entity_nGt_after_url", `https://example.com/a&nGt;ghbdtn`, `https://example.com/a&nGt;привет`},
		{"entity_numeric_leading_zeros", `https://example.com/abc&#0000000160;ghbdtn`, `https://example.com/abc&#0000000160;привет`},
		{"layout_leading_lt_bolshe", `<jkmit`, `Больше`},
		{"layout_leading_lt_bank", `<fyr`, `Банк`},
		{"layout_internal_lt_nebo", `YT<J`, `НЕБО`},
		{"layout_mixed_script_lt_upper", `ОБHF<JNRF`, `ОБРАБОТКА`},
		{"layout_trailing_lyublyu", `k.,k.`, `люблю`},
		{"layout_trailing_hleb", `[kt,`, `хлеб`},
		{"layout_trailing_krasivuyu", `rhfcbde.`, `красивую`},
		{"layout_trailing_znayu", `pyf.`, `знаю`},
		{"layout_trailing_pesnyu", `gtcy.`, `песню`},
		{"layout_trailing_menyu", `vty.`, `меню`},
		{"layout_trailing_reshayu", `htif.`, `решаю`},
		{"layout_punct_preserved", `Ghbdtn, vbh!`, `Привет, мир!`},
		{"merge_3_to_1_lower", `в ме сте`, `вместе`},
		{"merge_3_to_1_sent_start", `В ме сте`, `Вместе`},
		{"merge_sent_start_oov", `П ривет`, `Привет`},
		{"merge_sent_start_spasibo", `С пасибо`, `Спасибо`},
		{"merge_kogo_nibud", `кого нибудь`, `кого-нибудь`},
		{"typo_ovochnye", `овочные консервы`, `овощные консервы`},
		{"typo_doshklnikov", `прописи для дошклников 5-6 лет отзывы`, `прописи для дошкольников 5-6 лет отзывы`},
		{"split_kupittelefon", `купитьтелефон`, `купить телефон`},
	}
	for _, tc := range positiveCases {
		t.Run("pos_safe_"+tc.name, func(t *testing.T) {
			if got := eng.Fix(tc.in); got != tc.want {
				t.Errorf("Safe Fix(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
		t.Run("pos_balanced_"+tc.name, func(t *testing.T) {
			if got := bal.Fix(tc.in); got != tc.want {
				t.Errorf("Balanced Fix(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// 5. Linear-time O(N) guarantee on adversarial unclosed HTML declarations, PIs, comments,
	//    quotes, trailing punctuation runs, and dense entity chains.
	for _, tc := range []struct {
		name string
		in   string
	}{
		{"unclosed_decl", strings.Repeat("<!a", 15000)},
		{"unclosed_pi", strings.Repeat("<?a", 15000)},
		{"unclosed_comment", strings.Repeat("<!--", 15000)},
		{"unclosed_attr_quote", strings.Repeat(`<div a="x`, 5000)},
		{"trailing_dots_after_br", "<br>слово" + strings.Repeat(".", 4000)},
		{"alternating_punct_after_cyr", strings.Repeat("a", 4000) + "я" + strings.Repeat(".!", 2000)},
		{"alternating_punct_after_url", "https://" + strings.Repeat("a", 4000) + strings.Repeat(".!", 2000)},
		{"dense_nbsp_chain", strings.Repeat("a&nbsp;", 5000)},
		{"unpaired_quote_url_nbsp_chain", "a" + strings.Repeat(`&nbsp;"https://a.ru/x`, 2000) + "."},
		{"unclosed_doctype_bracket", strings.Repeat("<!a[", 15000)},
		{"doctype_bracket_tail_lt", strings.Repeat("<!a[", 5000) + "]<>"},
		{"doctype_bracket_comment_tail_lt", strings.Repeat("<!a[<!--", 5000) + "-->]<>"},
		{"doctype_bracket_quote_tail_lt", strings.Repeat(`<!a["`, 5000) + `"]<>`},
		{"unterminated_xml_entities", strings.Repeat("&aaaa", 15000)},
		{"unterminated_ogham_xml_entities", strings.Repeat("a&b\u1680", 15000)},
		{"markdown_url_chain", strings.Repeat("[a](https://a.ru/x", 5000)},
		{"unclosed_paren_markdown_chain", strings.Repeat("(((((](", 5000)},
		{"markdown_nested_paren_unclosed", strings.Repeat("](https://a.ru/x", 5000) + ")"},
		{"repeated_open_parens_with_dot", strings.Repeat("(", 20000) + "."},
		{"repeated_guillemets_with_dot", strings.Repeat("«", 20000) + "."},
		{"repeated_open_parens_then_md_nonlink", strings.Repeat("(", 10000) + strings.Repeat("](a)", 5000)},
		{"angle_autolink_unclosed_chain", strings.Repeat("<https://a.ru/x", 5000) + ">"},
		{"dtd_quote_repeat_unclosed", strings.Repeat(`<!a[ "`, 4096) + `" ]x>`},
		{"dtd_pi_repeat_unclosed", strings.Repeat("<!a[ <?pi ", 4096) + "?> ]x>"},
		{"dtd_pi_double_repeat_unclosed", strings.Repeat("<!a[ <?pi ", 4096) + "?> <?pi ?> ]x>"},
		{"dtd_comment_repeat_unclosed", strings.Repeat("<!a[ <!-- ", 4096) + "--> ]x>"},
		{"dtd_quote_pi_repeat_unclosed", strings.Repeat("<!a[ 'x' <?pi ", 4096) + "?> ]x>"},
	} {
		t.Run("linear_"+tc.name, func(t *testing.T) {
			start := time.Now()
			_, dtdSteps := tokenizeWithStats(tc.in)
			if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
				t.Errorf("tokenize(%s) took %v (> 200ms), possible non-linear scan", tc.name, elapsed)
			}
			if dtdSteps > 4*len(tc.in) {
				t.Errorf("tokenize(%s) dtdSteps=%d > 4*len(%d), non-linear DTD scan", tc.name, dtdSteps, len(tc.in))
			}
		})
	}

	// 5b. Exact scaling check (N -> 2N -> 4N) on DTD step counts and coordinates after Unicode/Markdown URLs.
	for _, sc := range []struct {
		name  string
		build func(n int) string
	}{
		{"dtd_quote_scaling", func(n int) string { return strings.Repeat(`<!a[ "`, n) + `" ]x>` }},
		{"dtd_pi_scaling", func(n int) string { return strings.Repeat("<!a[ <?pi ", n) + "?> ]x>" }},
		{"dtd_pi_double_scaling", func(n int) string { return strings.Repeat("<!a[ <?pi ", n) + "?> <?pi ?> ]x>" }},
		{"dtd_comment_scaling", func(n int) string { return strings.Repeat("<!a[ <!-- ", n) + "--> ]x>" }},
	} {
		t.Run("scaling_"+sc.name, func(t *testing.T) {
			s1 := sc.build(512)
			s2 := sc.build(1024)
			s4 := sc.build(2048)
			_, st1 := tokenizeWithStats(s1)
			_, st2 := tokenizeWithStats(s2)
			_, st4 := tokenizeWithStats(s4)
			if st4 > 4*len(s4) || st4 > 5*st1 || st2 > 3*st1 {
				t.Errorf("%s non-linear DTD steps: N=512->%d, N=1024->%d, N=2048->%d (len4=%d)",
					sc.name, st1, st2, st4, len(s4))
			}
		})
	}
	t.Run("coords_after_emoji_and_markdown_url", func(t *testing.T) {
		in := "😀 [ссылка](https://example.com/search?flags=a&unused;ghbdtn)vbh"
		res := eng.Check(in)
		if res.Corrected != "😀 [ссылка](https://example.com/search?flags=a&unused;ghbdtn)мир" {
			t.Fatalf("unexpected Corrected = %q", res.Corrected)
		}
		if len(res.Corrections) != 1 {
			t.Fatalf("want 1 correction, got %d: %+v", len(res.Corrections), res.Corrections)
		}
		c := res.Corrections[0]
		wantByteStart := strings.LastIndex(in, "vbh")
		wantRunePos := len([]rune(in[:wantByteStart]))
		if c.ByteStart != wantByteStart || c.ByteEnd != len(in) || c.Pos != wantRunePos || c.Col != wantRunePos {
			t.Errorf("bad coords: got byte=[%d,%d) pos=%d col=%d, want byte=[%d,%d) pos=%d col=%d",
				c.ByteStart, c.ByteEnd, c.Pos, c.Col, wantByteStart, len(in), wantRunePos, wantRunePos)
		}
	})

	// 6. XML roundtrip verification: fixed XML with DOCTYPE internal DTD subsets and
	//    custom entity references must parse cleanly with encoding/xml and resolve entities.
	xmlRoundtrips := []struct {
		name     string
		in       string
		entities map[string]string
		wantText string
	}{
		{
			name:     "doctype_sku_entity",
			in:       `<!DOCTYPE SKU [<!ENTITY ghbdtn "hello">]><SKU>&ghbdtn;</SKU>`,
			entities: map[string]string{"ghbdtn": "hello"},
			wantText: "hello",
		},
		{
			name:     "doctype_root_layout_and_text",
			in:       `<!DOCTYPE ghbdtn [<!ENTITY vbh "hello"> <!ENTITY rb "]">]><ghbdtn>&vbh; &rb; ghbdtn</ghbdtn>`,
			entities: map[string]string{"vbh": "hello", "rb": "]"},
			wantText: "hello ] привет",
		},
		{
			name:     "doctype_unicode_cyrillic_entity",
			in:       `<!DOCTYPE SKU [<!ENTITY _моя_сущность "hello">]><SKU>abc&_моя_сущность; vbh</SKU>`,
			entities: map[string]string{"_моя_сущность": "hello"},
			wantText: "abchello мир",
		},
	}
	for _, tc := range xmlRoundtrips {
		for _, mode := range []struct {
			label string
			e     *Engine
		}{{"safe", eng}, {"balanced", bal}} {
			t.Run("xml_roundtrip_"+mode.label+"_"+tc.name, func(t *testing.T) {
				fixed := mode.e.Fix(tc.in)
				dec := xml.NewDecoder(strings.NewReader(fixed))
				dec.Entity = tc.entities
				var gotText strings.Builder
				for {
					tok, err := dec.Token()
					if err == io.EOF {
						break
					}
					if err != nil {
						t.Fatalf("xml.Decoder failed on %q: %v", fixed, err)
					}
					if cd, ok := tok.(xml.CharData); ok {
						gotText.Write(cd)
					}
				}
				if gotText.String() != tc.wantText {
					t.Errorf("XML text = %q, want %q (fixed=%q)", gotText.String(), tc.wantText, fixed)
				}
			})
		}
	}
}
