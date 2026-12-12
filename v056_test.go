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
	v056ModelOnce sync.Once
	v056ModelEng  *Engine
	v056ModelErr  error
)

func loadV056Model(t *testing.T) *Engine {
	t.Helper()
	v056ModelOnce.Do(func() {
		v056ModelEng, v056ModelErr = Load("model")
	})
	if v056ModelErr != nil {
		t.Fatalf("Load(model): %v", v056ModelErr)
	}
	return v056ModelEng
}

// TestV056MergeGuardAndCompoundPrefix guards both systemic Zero-Harm fixes in segment.go:
//  1. tryMergeTokens direct 2->1 merge (step 3a) never glues a valid Russian word onto a trailing
//     single-letter OOV token (abbreviations with dots, units/sizes, uppercase designations,
//     colloquial particles), while keeping genuine split-word 2->1 merges ("жизн ь", "приве т",
//     "ч то", "в далеке"), 3->1 fragmented merges ("в ме сте", "до л г"), and hyphenated
//     prepositions ("из за", "из под").
//  2. Unconditional bound compound component "инвест" (before the bigram split branch, plus
//     isSolidRussianCompoundPrefix and isRussianCompoundPrefix) prevents false 1->2 splits and
//     spurious hyphens on OOV compounds even when noisy bigrams exist ("инвестстандарту",
//     "инвестстандарт", "инвестсоглашения", "инвесткомитет", "инвестплощадка", etc.).
func TestV056MergeGuardAndCompoundPrefix(t *testing.T) {
	eng := loadV056Model(t)

	keepBothProfiles := []string{
		// Abbreviations with period after valid preposition/word
		"по п. 2 статьи",
		"ст. 15 по п. 3",
		"дом на м. Сокольники",
		"до н. э.",
		"в IV веке до н. э. здесь жили люди",
		"по д. 12 прошли работы",
		"но т.к. ткань не тянется",
		"Ну т.е. как его носить-то?",
		// Units, sizes, and standalone single-letter OOV tokens without period
		"на м",
		"по п",
		"до м",
		"по д",
		"по л",
		"за л",
		"на ш",
		"цена 500 руб. на м",
		"на размер больше м и роста выше 160",
		"Размер м и л очень отличаются",
		// Colloquial enclitic particles after valid words
		"сказал, что б сама выбирала",
		"но ж надо было спросить",
		"у ж лучше подождать",
		// OOV compounds protected purely by the bound "инвест" compound guard (including
		// "инвестстандарту" where noisy bigram "инвест стандарту" exists in bigrams.tsv.gz)
		"инвестстандарт",
		"инвестстандарту",
		"инвестсоглашение",
		"инвестсоглашения",
		"инвесткомитет",
		"инвестплощадка",
		"инвестраунд",
		"инвесткопилка",
		"подготовили инвестсоглашения по проекту",
		// Documented 2->1 Zero-Harm trade-off: valid left Russian word + trailing single-letter OOV
		// stays unchanged rather than risking corruption of abbreviations/units/particles.
		"сто л",
		"стал ь",
		"идё т",
		"новы й",
		"план ы",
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

	// Verify OOV invest-* samples truly rely on the bound "инвест" guard (not vocabulary lookup).
	for _, oov := range []string{"инвестстандарт", "инвестстандарту", "инвестсоглашение", "инвестсоглашения", "инвесткомитет", "инвестраунд"} {
		if eng.InVocab(oov) {
			t.Errorf("expected %q to be OOV (protected by bound инвест guard), got InVocab=true", oov)
		}
	}

	// Positive merge controls (2->1 with !v0, 3->1 in step 1, and hyphenated prepositions) MUST remain intact.
	positiveMerges := []struct{ in, want string }{
		{"жизн ь прекрасна", "жизнь прекрасна"},
		{"приве т друг", "привет друг"},
		{"ч то произошло", "что произошло"},
		{"в далеке", "вдалеке"},
		{"н аучиться", "научиться"},
		{"П ривет", "Привет"},
		{"е щё один", "ещё один"},
		{"в ме сте", "вместе"},
		{"до л г", "долг"},
		{"отменили встречу из за дождя", "отменили встречу из-за дождя"},
		{"из под стола", "из-под стола"},
		{"кого нибудь", "кого-нибудь"},
		{"ни кого не было", "никого не было"},
	}
	for _, prof := range profiles {
		for _, tc := range positiveMerges {
			if got := eng.FixWithOptions(tc.in, Options{Profile: prof}); got != tc.want {
				t.Errorf("profile=%v Fix(%q) = %q, want %q", prof, tc.in, got, tc.want)
			}
		}
	}
}

// TestV056LexiconPublicNamesAndRulemmaSync guards all v0.5.6 (model 2026.12.12)
// Layer-2 dictionary updates and rulemma v0.8.4 (2026.12.14) sync in both Safe and Balanced:
//   - Everyday/public-law/legal-news/business paradigms strictly in Layer 2 (STRICT_LAYER2_PARADIGMS):
//     алабай* (10), правозащита* (6), положенец* (10), инвестрешение* (9),
//     инвестпрограмма* (10), инвесткомпания* (9), инвестфонд* (10, pre-existing in OpenCorpora),
//     инвестклимат* (5), инвестбанк* (10), инвестпортфель* (10).
//   - Well-attested public surnames strictly in Layer 2 (STRICT_LAYER2_SURNAMES):
//     беглов* (5 masculine singular forms) and invariable кличко (1).
//   - Synced rulemma v0.8.4 (2026.12.14) modern lexicon additions: флис* (5) + флисовый* (12).
//   - Positive layout/typo controls ("Tdutybq Поддубный" -> "Евгений Поддубный") and
//     client-truncated wontfix tokens remain outside vocabulary.
func TestV056LexiconPublicNamesAndRulemmaSync(t *testing.T) {
	eng := loadV056Model(t)

	keepBothProfiles := []string{
		// алабай* (10 forms + curated synthetic context)
		"алабай", "алабая", "алабаю", "алабаем", "алабае",
		"алабаи", "алабаев", "алабаям", "алабаями", "алабаях",
		"хозяин потерял алабая во дворе",
		// правозащита* (6 singular forms + curated synthetic contexts)
		"правозащита", "правозащиты", "правозащите", "правозащиту", "правозащитой", "правозащитою",
		"эксперты обсуждали правозащиту на конференции",
		"вопросы правозащиты рассмотрели на заседании",
		// положенец* (10 forms + curated synthetic context)
		"положенец", "положенца", "положенцу", "положенцем", "положенце",
		"положенцы", "положенцев", "положенцам", "положенцами", "положенцах",
		"в статье упомянули положенца",
		// инвест* Layer-2 paradigms + curated synthetic context
		"инвестрешение", "инвестрешения", "инвестрешению", "инвестрешением", "инвестрешении",
		"инвестрешений", "инвестрешениям", "инвестрешениями", "инвестрешениях",
		"компания пересмотрела все инвестрешения на год",
		"инвестпрограмма", "инвестпрограммы", "инвестпрограмму", "инвестпрограмм",
		"инвесткомпания", "инвесткомпании", "инвесткомпаний",
		"инвестфонд", "инвестфонды", "инвестфондов",
		"инвестклимат", "инвестклимата",
		"инвестбанк", "инвестбанки", "инвестбанков",
		"инвестпортфель", "инвестпортфеля", "инвестпортфелей",
		// Well-attested public surnames strictly in Layer 2
		"беглов", "беглова", "беглову", "бегловым", "беглове",
		"Беглов выступил на рабочей встрече",
		"кличко",
		"Кличко",
		"Кличко дал короткое интервью",
		// Synced rulemma v0.8.4 (2026.12.14) modern lexicon additions
		"флис", "флиса", "флису", "флисом", "флисе",
		"флисовый", "флисовая", "флисовое", "флисовые", "флисового", "флисовой",
		"флисовых", "флисовому", "флисовым", "флисовыми", "флисовом", "флисовую",
		"тёплая флисовая куртка из мягкого флиса",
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

	// Skipped form from rulemma remains outside vocabulary.
	if eng.InVocab("хой") {
		t.Errorf("InVocab(%q) = true, want false", "хой")
	}

	// Positive layout control: real EN->RU keyboard layout error in a capitalized Russian name.
	if got := eng.FixLayout("Tdutybq Поддубный"); got != "Евгений Поддубный" {
		t.Errorf("FixLayout(Tdutybq Поддубный) = %q", got)
	}
	if got := eng.Fix("Tdutybq Поддубный выступил на встрече"); got != "Евгений Поддубный выступил на встрече" {
		t.Errorf("Fix(Safe, Tdutybq...) = %q", got)
	}

	// Positive controls: existing valid neighbors, typos, and documented lowercase surname trade-off.
	for _, prof := range profiles {
		for _, tc := range []struct{ in, want string }{
			{"слабая", "слабая"},
			{"белов", "белов"},
			{"белова", "белова"},
			{"кличке", "кличке"},
			{"положена", "положена"},
			{"полотенца", "полотенца"},
			{"полотенцем", "полотенцем"},
			{"положение", "положение"},
			{"положены", "положены"},
			{"купитьтелефон", "купить телефон"},
			{"проволка стальная", "проволока стальная"},
			{"овочные культуры", "овощные культуры"},
		} {
			if got := eng.FixWithOptions(tc.in, Options{Profile: prof}); got != tc.want {
				t.Errorf("profile=%v Fix(%q) = %q, want %q", prof, tc.in, got, tc.want)
			}
		}
		for _, kept := range []string{
			"заявление беглова опубликовали утром",
			"бой кличко состоялся вчера",
		} {
			if got := eng.FixWithOptions(kept, Options{Profile: prof}); got != kept {
				t.Errorf("profile=%v Fix(%q) = %q, want %q (documented Layer-2 public-name trade-off)", prof, kept, got, kept)
			}
		}
	}

	// Client-truncated fragments (wontfix) must stay outside vocabulary and remain flagged as changed.
	for _, trunc := range []string{
		"объед", "време", "мужчи", "родител", "участ", "характе",
		"посл", "отдель", "организаци", "автом", "бизне", "верси",
		"минист", "помощ", "развити", "специ", "спортс", "террит", "материа",
	} {
		if eng.InVocab(trunc) {
			t.Errorf("truncated wontfix token %q must not be in vocabulary", trunc)
		}
		for _, prof := range profiles {
			if res := eng.CheckWithOptions(trunc, Options{Profile: prof}); !res.Changed {
				t.Errorf("profile=%v truncated wontfix token %q unexpectedly left unchanged", prof, trunc)
			}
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
		// алабай* (10)
		"алабай", "алабая", "алабаю", "алабаем", "алабае",
		"алабаи", "алабаев", "алабаям", "алабаями", "алабаях",
		// правозащита* (6)
		"правозащита", "правозащиты", "правозащите", "правозащиту", "правозащитой", "правозащитою",
		// положенец* (10)
		"положенец", "положенца", "положенцу", "положенцем", "положенце",
		"положенцы", "положенцев", "положенцам", "положенцами", "положенцах",
		// инвест* curated Layer-2 paradigms (63: 53 new + 10 pre-existing инвестфонд*)
		"инвестрешение", "инвестрешения", "инвестрешению", "инвестрешением", "инвестрешении",
		"инвестрешений", "инвестрешениям", "инвестрешениями", "инвестрешениях",
		"инвестпрограмма", "инвестпрограммы", "инвестпрограмме", "инвестпрограмму", "инвестпрограммой", "инвестпрограммою",
		"инвестпрограмм", "инвестпрограммам", "инвестпрограммами", "инвестпрограммах",
		"инвесткомпания", "инвесткомпании", "инвесткомпанию", "инвесткомпанией", "инвесткомпаниею",
		"инвесткомпаний", "инвесткомпаниям", "инвесткомпаниями", "инвесткомпаниях",
		"инвестфонд", "инвестфонда", "инвестфонду", "инвестфондом", "инвестфонде",
		"инвестфонды", "инвестфондов", "инвестфондам", "инвестфондами", "инвестфондах",
		"инвестклимат", "инвестклимата", "инвестклимату", "инвестклиматом", "инвестклимате",
		"инвестбанк", "инвестбанка", "инвестбанку", "инвестбанком", "инвестбанке",
		"инвестбанки", "инвестбанков", "инвестбанкам", "инвестбанками", "инвестбанках",
		"инвестпортфель", "инвестпортфеля", "инвестпортфелю", "инвестпортфелем", "инвестпортфеле",
		"инвестпортфели", "инвестпортфелей", "инвестпортфелям", "инвестпортфелями", "инвестпортфелях",
		// Public surnames (6)
		"беглов", "беглова", "беглову", "бегловым", "беглове",
		"кличко",
		// rulemma v0.8.4 (2026.12.14) modern lexicon additions (17)
		"флис", "флиса", "флису", "флисом", "флисе",
		"флисовый", "флисовая", "флисовое", "флисовые", "флисового", "флисовой",
		"флисовых", "флисовому", "флисовым", "флисовыми", "флисовом", "флисовую",
	}
	seen := make(map[string]struct{}, len(strictLayer2))
	for _, s := range strictLayer2 {
		if _, dup := seen[s]; dup {
			t.Fatalf("duplicate entry %q in strictLayer2 slice", s)
		}
		seen[s] = struct{}{}
	}
	if len(seen) != 112 {
		t.Fatalf("expected 112 unique Layer-2 forms (102 newly added + 10 pre-existing инвестфонд*), got %d", len(seen))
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
}
