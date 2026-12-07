package ruspell

import (
	"sync"
	"testing"
)

var (
	v052ModelOnce sync.Once
	v052ModelEng  *Engine
	v052ModelErr  error
)

func loadV052Model(t *testing.T) *Engine {
	t.Helper()
	v052ModelOnce.Do(func() {
		v052ModelEng, v052ModelErr = Load("model")
	})
	if v052ModelErr != nil {
		t.Fatalf("Load(model): %v", v052ModelErr)
	}
	return v052ModelEng
}

func TestV052LayoutHyphenShortOOVAndCommaLists(t *testing.T) {
	eng := loadV052Model(t)
	thin := New()

	// Hyphenated OOV ASCII model codes must never convert (loaded and no-model)
	preserveBoth := []string{
		"tp-cd 18/70-c li-i bl",
		"cnt-ptr",
		"vt-cd",
		"m-atx",
		"pc-xt",
		"d-sub",
	}
	for _, in := range preserveBoth {
		if got := eng.FixLayout(in); got != in {
			t.Errorf("loaded FixLayout(%q) = %q, want %q", in, got, in)
		}
		if got := thin.FixLayout(in); got != in {
			t.Errorf("thin FixLayout(%q) = %q, want %q", in, got, in)
		}
		if got := eng.Fix(in); got != in {
			t.Errorf("loaded Fix(%q) = %q, want %q", in, got, in)
		}
	}

	// Known hyphenated Russian words must keep converting in both loaded and no-model modes
	knownHyphen := []struct{ in, want string }{
		{"rnj-nj", "кто-то"},
		{"bp-pf", "из-за"},
		{"gj-heccrb", "по-русски"},
		{"gj-k.,jve", "по-любому"},
	}
	for _, tc := range knownHyphen {
		if got := eng.FixLayout(tc.in); got != tc.want {
			t.Errorf("loaded FixLayout(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got := thin.FixLayout(tc.in); got != tc.want {
			t.Errorf("thin FixLayout(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Short 3- and 4-char OOV ASCII codes beside wrong-layout Russian must never turn into OOV Cyrillic
	// when a dictionary model is loaded (and Pass 2 must not jump across unconverted Latin like "fe").
	loadedCases := []struct{ in, want string }{
		{"cvt fe regbnm", "cvt fe купить"},
		{"dpf regbnm", "dpf купить"},
		{"vvt regbnm", "vvt купить"},
		{"qxzp regbnm", "qxzp купить"},
		// Non-ASCII unconverted Latin/diacritic words must also act as Pass 2 barriers on both sides
		{"d café ghbdtn", "d café привет"},
		{"ghbdtn café d", "привет café d"},
		{"d München ghbdtn", "d München привет"},
		{"ghbdtn München d", "привет München d"},
		// 3-char vowelless codes in Latin model lists (space and single comma)
		{", xtr, deore xt", ", xtr, deore xt"},
		{"shimano xtr, deore xt", "shimano xtr, deore xt"},
		{"shimano xtr", "shimano xtr"},
		{"xtr, deore xt", "xtr, deore xt"},
		{"deore xt, xtr", "deore xt, xtr"},
		// Standalone and non-comma/double-comma or strong-adjacent controls
		{"xtr", "чек"},
		{"xtr,, deore", "чек,, deore"},
		{"shimano; xtr", "shimano; чек"},
		{"iphone xtr regbnm", "iphone чек купить"},
		{"iphone rfr gthtpfuhepbnm", "iphone как перезагрузить"},
		{"купить iphone bkb samsung", "купить iphone или samsung"},
		{"fg brc pthrfkj", "fg икс зеркало"},
		{"lyc bdfyjdj yjen,erb", "lyc иваново ноутбуки"},
		{`rjhpbyf lkz hdd 3,5"`, `корзина для hdd 3,5"`},
		{"vf[ dt,", "мах веб"},
		// Preserve v0.5.1 comma break for vowel-bearing enPlausibleCollision ("keys")
		{"keys mx, logitech", "луны mx, logitech"},
		{"logitech, keys", "logitech, луны"},
	}
	for _, tc := range loadedCases {
		if got := eng.FixLayout(tc.in); got != tc.want {
			t.Errorf("FixLayout(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got := eng.Fix(tc.in); got != tc.want {
			t.Errorf("Fix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestV052FindRepeatWordsBoundariesAndCase(t *testing.T) {
	eng := loadV052Model(t)
	opts := Options{FindRepeatWords: true}

	noRepeats := []string{
		"Eau de Parfum, Le Parfum, Parfum, Extrait de Parfum.",
		"Kuga, kuga.",
		"Kuga, kuga,",
		"Обновление ПО по USB.",
		"инструкция по ПО",
		"все всё поняли",
		"все все\u0308 поняли",
		"окно\u0301 окно",
		"foo_ foo",
		"C C#",
		"#tag #tag",
		"100 100",
		"1,5 1,5",
		"слово 100 слово",
		"слово <br> слово",
		"слово https://example.com слово",
		"привет (привет)",
		`("привет" привет)`,
		"ghbdtn, привет",
		"слово\nслово",
	}
	for _, in := range noRepeats {
		res := eng.CheckWithOptions(in, opts)
		for _, c := range res.Corrections {
			if c.Kind == KindRepeat {
				t.Errorf("unexpected KindRepeat for %q: %+v", in, c)
			}
		}
	}

	// Layout takes priority over repeat on wrong-layout pairs
	resLayout := eng.CheckWithOptions("ghbdtn ghbdtn", opts)
	if resLayout.Corrected != "привет привет" {
		t.Errorf("ghbdtn ghbdtn -> %q, want %q", resLayout.Corrected, "привет привет")
	}
	for _, c := range resLayout.Corrections {
		if c.Kind == KindRepeat {
			t.Errorf("unexpected KindRepeat on layout pair: %+v", c)
		}
	}

	// Positive repeats with clean Word (no attached comma/paren)
	wantRepeats := []struct {
		in    string
		words []string
	}{
		{"Parfum Parfum,", []string{"Parfum"}},
		{"the the, the", []string{"the"}},
		{"На на стол", []string{"на"}},
		{"В в комнате", []string{"в"}},
		{"НА НА СТОЛ", []string{"НА"}},
		{"ПО по по USB", []string{"по"}},
		{"на на на", []string{"на", "на"}},
		{"(привет привет)", []string{"привет"}},
		{"C++ C++,", []string{"C++"}},
		{"C# C#,", []string{"C#"}},
		{"C# C#", []string{"C#"}},
		{"все\u0308 все\u0308", []string{"все\u0308"}},
		{"окно\u0301 окно\u0301", []string{"окно\u0301"}},
		{"foo_ foo_", []string{"foo_"}},
		{"слово\u00a0слово", []string{"слово"}},
		{"s24 s24", []string{"s24"}},
	}
	for _, tc := range wantRepeats {
		res := eng.CheckWithOptions(tc.in, opts)
		var got []string
		for _, c := range res.Corrections {
			if c.Kind == KindRepeat {
				got = append(got, c.Word)
				if tc.in[c.ByteStart:c.ByteEnd] != c.Word {
					t.Errorf("span mismatch for %q: slice=%q word=%q", tc.in, tc.in[c.ByteStart:c.ByteEnd], c.Word)
				}
			}
		}
		if len(got) != len(tc.words) {
			t.Fatalf("CheckWithOptions(%q) repeats=%v, want %v (all=%+v)", tc.in, got, tc.words, res.Corrections)
		}
		for i := range got {
			if got[i] != tc.words[i] {
				t.Errorf("CheckWithOptions(%q) repeat[%d]=%q, want %q", tc.in, i, got[i], tc.words[i])
			}
		}
	}

	// Exact UTF-8 / rune / UTF-16 coordinates with surrogate-pair emoji and trailing comma
	emojiIn := "😀 Parfum Parfum,"
	resEmoji := eng.CheckWithOptions(emojiIn, opts)
	if len(resEmoji.Corrections) != 1 || resEmoji.Corrections[0].Kind != KindRepeat {
		t.Fatalf("emoji repeat expected 1 KindRepeat, got %+v", resEmoji.Corrections)
	}
	c := resEmoji.Corrections[0]
	// "😀" (4 UTF-8 bytes, 1 rune, 2 UTF-16) + " " (1) + "Parfum" (6) + " " (1) => byte 12, rune 9, utf16 10
	if c.Word != "Parfum" || c.ByteStart != 12 || c.ByteEnd != 18 || c.Pos != 9 || c.Len != 6 || c.Col != 9 || c.UTF16Pos != 10 || c.UTF16Len != 6 {
		t.Errorf("emoji repeat coords mismatch: %+v", c)
	}

	// Exact UTF-8 / rune / UTF-16 coordinates for combining diaeresis & acute stress repeats
	combIn := "все\u0308 все\u0308"
	resComb := eng.CheckWithOptions(combIn, opts)
	if len(resComb.Corrections) != 1 || resComb.Corrections[0].Kind != KindRepeat {
		t.Fatalf("combining repeat expected 1 KindRepeat, got %+v", resComb.Corrections)
	}
	cc := resComb.Corrections[0]
	// "все" (6 bytes, 3 runes, 3 UTF-16) + "\u0308" (2 bytes, 1 rune, 1 UTF-16) + " " (1 byte, 1 rune, 1 UTF-16) => byte 9..17, rune 5 len 4, utf16 5 len 4
	if cc.Word != "все\u0308" || cc.ByteStart != 9 || cc.ByteEnd != 17 || cc.Pos != 5 || cc.Len != 4 || cc.UTF16Pos != 5 || cc.UTF16Len != 4 {
		t.Errorf("combining repeat coords mismatch: %+v", cc)
	}

	// Inline '#' hashtags/fragments remain separated, while standalone '#tag' stays tokTag
	toksHash := tokenize("#tag word#anchor слово#тег C#")
	if len(toksHash) < 2 || toksHash[0].Kind != tokTag || toksHash[0].Text != "#tag" {
		t.Errorf("leading hashtag broken: %+v", toksHash)
	}
	if last := toksHash[len(toksHash)-1]; last.Kind != tokWord || last.Text != "C#" {
		t.Errorf("trailing C# token broken: %+v", last)
	}
	if got := eng.Fix("могозин#"); got != "магазин#" {
		t.Errorf("cyrillic trailing '#' typo fix broken: got %q", got)
	}
}

func TestV052MergeBoundariesExplicitYoAndHyphenPrefixes(t *testing.T) {
	eng := loadV052Model(t)

	// External merge boundaries: reject unit/formula separators, allow spaces/quotes/parens/HTML
	for _, prof := range []Profile{ProfileSafe, ProfileBalanced} {
		opts := Options{Profile: prof}
		preserve := []string{
			"батарея на 42 Вт*ч или 60 Вт*ч",
			"батарея на 42 Вт×ч или 60 Вт×ч",
			"батарея на 42 Вт&times;ч или 60 Вт&times;ч",
			"батарея на 42 Вт&#215;ч или 60 Вт&#215;ч",
			"мощность 12 кВт·ч или 15 кВт·ч",
			"мощность 12 кВт&middot;ч или 15 кВт&middot;ч",
			"расход 5 м/ч или 6 м/ч",
			"не защищают от слёживания",
			"с полулитром холодного напитка",
			"около полулитра воды",
			"аудиоинтервью с экспертом",
			"автопроизводитель",
			"фоторобот",
		}
		for _, in := range preserve {
			res := eng.CheckWithOptions(in, opts)
			if res.Corrected != in {
				t.Errorf("prof=%v Fix(%q) = %q, want unchanged (corrs=%+v)", prof, in, res.Corrected, res.Corrections)
			}
		}
	}

	// Synthetic unit check for explicit 'ё' merge guard even when the OOV word is NOT in model
	synth := NewWithUnigrams(map[string]uint32{
		"от":           200000,
		"отслеживания": 500,
		"еще":          50000,
		"придется":     10000,
		"вместе":       20000,
		"чили":         500,
		"или":          150000,
	}, []string{"кого-нибудь", "чем-нибудь", "полу-литром", "мини-завод", "интернет-магазин", "прямо-таки"})
	if got := synth.Fix("от слёживания"); got != "от слёживания" {
		t.Errorf("synthetic ё guard failed: got %q", got)
	}
	if got := synth.Fix("42 Вт*ч или"); got != "42 Вт*ч или" {
		t.Errorf("synthetic left * boundary failed: got %q", got)
	}
	if got := eng.Fix("Ничего из того,ч то произошло."); got != "Ничего из того,что произошло." {
		t.Errorf("comma-no-space left boundary merge = %q, want %q", got, "Ничего из того,что произошло.")
	}
	if got := eng.Fix("42 Вт.ч или 60"); got != "42 Вт.ч или 60" {
		t.Errorf("dot unit left boundary failed: got %q", got)
	}
	if got := synth.Fix("е щё"); got != "ещё" {
		t.Errorf("explicit ё verified merge failed: got %q, want %q", got, "ещё")
	}
	if got := synth.Fix("Е ЩЁ"); got != "ЕЩЁ" {
		t.Errorf("explicit Ё ALL_CAPS merge failed: got %q, want %q", got, "ЕЩЁ")
	}
	if got := synth.Fix("при дётся"); got != "придётся" {
		t.Errorf("explicit ё merge 'при дётся' = %q, want %q", got, "придётся")
	}
	if got := synth.Fix("(в ме сте)"); got != "(вместе)" {
		t.Errorf("paren 3->1 merge = %q, want %q", got, "(вместе)")
	}
	if got := synth.Fix("«в ме сте»"); got != "«вместе»" {
		t.Errorf("guillemet 3->1 merge = %q, want %q", got, "«вместе»")
	}
	if got := synth.Fix("<p>в ме сте</p>"); got != "<p>вместе</p>" {
		t.Errorf("HTML tag 3->1 merge = %q, want %q", got, "<p>вместе</p>")
	}
	if got := synth.Fix("текст&nbsp;в ме сте&nbsp;конец"); got != "текст&nbsp;вместе&nbsp;конец" {
		t.Errorf("HTML nbsp 3->1 merge = %q, want %q", got, "текст&nbsp;вместе&nbsp;конец")
	}
	if got := synth.Fix("42 Вт&times;ч или 60"); got != "42 Вт&times;ч или 60" {
		t.Errorf("HTML &times; left boundary failed: got %q", got)
	}
	if got := synth.Fix("42 Вт&#215;ч или 60"); got != "42 Вт&#215;ч или 60" {
		t.Errorf("HTML &#215; left boundary failed: got %q", got)
	}
	if got := synth.Fix("в ме сте&times;2"); got != "в ме сте&times;2" {
		t.Errorf("HTML &times; right boundary on 3->1 failed: got %q", got)
	}
	if got := synth.Fix("в ме сте*2"); got != "в ме сте*2" {
		t.Errorf("right * boundary on 3->1 failed: got %q", got)
	}
	if got := synth.Fix("о чём нибудь"); got != "о чём-нибудь" {
		t.Errorf("hyphen merge ё preserve = %q, want %q", got, "о чём-нибудь")
	}
	// Hyphen prefix guard: block "полу-", keep "мини-", "интернет-", and "right == таки"
	if got := synth.Fix("полулитром"); got != "полулитром" {
		t.Errorf("suggestHyphenInsertion must reject 'полу-': got %q", got)
	}
	if got := synth.Fix("минизавод"); got != "мини-завод" {
		t.Errorf("suggestHyphenInsertion must keep 'мини-': got %q", got)
	}
	if got := synth.Fix("интернетмагазин"); got != "интернет-магазин" {
		t.Errorf("suggestHyphenInsertion must keep 'интернет-': got %q", got)
	}
	if got := synth.Fix("прямотаки"); got != "прямо-таки" {
		t.Errorf("suggestHyphenInsertion must keep 'прямо-таки': got %q", got)
	}
}

func TestV052ModelLexiconMocassinsAndOpenCoreWhitelist(t *testing.T) {
	eng := loadV052Model(t)

	// Bad OpenCorpora hyphenated полу-* forms and typo макасин* must not be in vocab
	for _, bad := range []string{"полу-литра", "полу-литру", "полу-литром", "полу-литре", "макасин", "макасины"} {
		if eng.InVocab(bad) {
			t.Errorf("InVocab(%q) = true, want false", bad)
		}
	}

	// Positive typo recovery: макасины -> мокасины (never магазины!) in both profiles
	typoPairs := []struct{ in, want string }{
		{"макасины для девочки", "мокасины для девочки"},
		{"макасины", "мокасины"},
		{"купить мужские макасины", "купить мужские мокасины"},
		{"могозины для девочки", "магазины для девочки"},
	}
	for _, prof := range []Profile{ProfileSafe, ProfileBalanced} {
		opts := Options{Profile: prof}
		for _, tc := range typoPairs {
			if got := eng.FixWithOptions(tc.in, opts); got != tc.want {
				t.Errorf("prof=%v Fix(%q) = %q, want %q", prof, tc.in, got, tc.want)
			}
		}
	}

	// Audited Layer-2 public vocabulary preserved in both Safe and Balanced
	preservePhrases := []string{
		"Росатом создал технологию производства изделий",
		"Ростех и Росавиация",
		"магний малат и глицинат",
		"мист для тела",
		"начос с сыром",
		"поке с лососем",
		"пеленальный комод",
		"спф в стике",
		"попытки додавить решение",
		"проблемы многолетних подтоплений",
		"мокасины и магазины",
	}
	for _, prof := range []Profile{ProfileSafe, ProfileBalanced} {
		opts := Options{Profile: prof}
		for _, in := range preservePhrases {
			res := eng.CheckWithOptions(in, opts)
			if res.Corrected != in || res.Changed {
				t.Errorf("prof=%v Fix(%q) = %q (changed=%v), want unchanged (corrs=%+v)", prof, in, res.Corrected, res.Changed, res.Corrections)
			}
		}
	}

	// Open Core boundary: custom brand-like tokens (synthetic examples) stay outside the
	// public model and are protected via zero-copy WithWhitelist.
	synthBrands := []struct {
		token  string
		phrase string
	}{
		{"малаз", "прибор марки малаз"},
		{"велтора", "набор серии велтора"},
		{"домоф", "датчик домоф про"},
		{"ревонт", "инструмент ревонт"},
	}
	wlTokens := make([]string, 0, len(synthBrands))
	for _, sb := range synthBrands {
		if eng.InVocab(sb.token) {
			t.Fatalf("synthetic token %q unexpectedly already in vocab", sb.token)
		}
		wlTokens = append(wlTokens, sb.token)
	}
	wl := eng.WithWhitelist(wlTokens...)
	for _, sb := range synthBrands {
		if got := wl.Fix(sb.phrase); got != sb.phrase {
			t.Errorf("WithWhitelist Fix(%q) = %q, want unchanged", sb.phrase, got)
		}
		if !wl.InVocab(sb.token) {
			t.Errorf("WithWhitelist InVocab(%q) = false, want true", sb.token)
		}
	}
	// Verify zero-copy isolation on at least one token that the base model actively mutates
	if baseOut := eng.Fix("могозин марка"); baseOut == "могозин марка" {
		t.Fatalf("expected base engine to fix synthetic near-collision token")
	}
	if got := eng.WithWhitelist("могозин").Fix("могозин марка"); got != "могозин марка" {
		t.Errorf("WithWhitelist failed to protect near-collision token: got %q", got)
	}
}
