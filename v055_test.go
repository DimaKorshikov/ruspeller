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
	v055ModelOnce sync.Once
	v055ModelEng  *Engine
	v055ModelErr  error
)

func loadV055Model(t *testing.T) *Engine {
	t.Helper()
	v055ModelOnce.Do(func() {
		v055ModelEng, v055ModelErr = Load("model")
	})
	if v055ModelErr != nil {
		t.Fatalf("Load(model): %v", v055ModelErr)
	}
	return v055ModelEng
}

// TestV055LexiconAndPublicNames guards all v0.5.5 (model 2026.12.11) dictionary
// updates in both Safe and Balanced profiles:
//   - Remaining 8 oblique/plural forms of блэкаут* strictly in Layer 2 valid_words
//     (блэкаут and блэкаута remain in Layer 1 unigrams).
//   - Full 10-form paradigm of modern Russian noun безвиз* strictly in Layer 2
//     (without merging spaced phrases like "без виз" / "без визы").
//   - Well-attested public surname умеров* (5 masculine singular forms) and invariable
//     public given name гади strictly in Layer 2 valid_words (STRICT_LAYER2_SURNAMES).
//   - Synced rulemma v0.8.2 (2026.12.12) plain Cyrillic modern lexicon additions
//     (буддлея*, калимба*, катальпа*, кордилина*, пилея*, приспособа*, трансформер*,
//     флизелин*, хойя* excluding skipped "хой") plus displaced Layer-1 boundary form
//     возвращаем retained in Layer 2.
//   - Positive typo, split, and client-truncation controls remain intact.
func TestV055LexiconAndPublicNames(t *testing.T) {
	eng := loadV055Model(t)

	keepBothProfiles := []string{
		// блэкаут* full 10-form paradigm + context
		"блэкаут", "блэкаута", "блэкауту", "блэкаутом", "блэкауте",
		"блэкауты", "блэкаутов", "блэкаутам", "блэкаутами", "блэкаутах",
		"Жители города предупредили о возможном блэкауте после аварии",
		// безвиз* full 10-form paradigm + context + spaced negative controls
		"безвиз", "безвиза", "безвизу", "безвизом", "безвизе",
		"безвизы", "безвизов", "безвизам", "безвизами", "безвизах",
		"Россиянам продлили безвиз в популярную соседнюю страну",
		"поездка без виз",
		"въезд без визы",
		"страна без виз",
		"жить без визы",
		// Well-attested public surname умеров* (strictly Layer 2)
		"умеров", "умерова", "умерову", "умеровым", "умерове",
		"Умеров: представители делегаций провели переговоры по видеосвязи",
		// Well-attested invariable public given name гади (strictly Layer 2)
		"гади",
		"Гади",
		"Гади Айзенкот заявил о готовности сформировать правительство",
		"Лидер оппозиции Гади Айзенкот заявил о готовности сформировать правительство",
		// rulemma v0.8.2 (2026.12.12) modern lexicon sync controls
		"флизелин", "флизелина", "флизелином", "флизелине", "флизелины",
		"трансформер", "трансформера", "трансформером", "трансформере", "трансформеры",
		"буддлея", "буддлеи", "буддлей",
		"катальпа", "катальпы", "катальпой",
		"кордилина", "кордилины", "кордилиной",
		"пилея", "пилеи", "пилей",
		"приспособа", "приспособы", "приспособой", "приспособ",
		"калимба", "калимбы", "калимбой", "калимб",
		"хойя", "хойи", "хойей",
		// Hyphenated rulemma v0.8.2 lemma excluded by CYR_RE in load_word_set still stays intact
		"кран-букса", "кран-буксы", "кран-буксе", "кран-буксу", "кран-буксой",
		"кран-букс", "кран-буксам", "кран-буксами", "кран-буксах",
		// Displaced Layer-1 boundary form (freq=60 -> Layer 2) stays protected
		"возвращаем",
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

	// Skipped form from rulemma v0.8.2 must stay out of vocabulary.
	if eng.InVocab("хой") {
		t.Errorf("InVocab(%q) = true, want false", "хой")
	}

	// Positive controls: existing valid neighbors, typos, splits, and client-truncated tokens.
	for _, prof := range profiles {
		for _, tc := range []struct{ in, want string }{
			{"ради", "ради"},
			{"гады", "гады"},
			{"зумеров", "зумеров"},
			{"кемерова", "кемерова"},
			{"кемерове", "кемерове"},
			{"купитьтелефон", "купить телефон"},
			{"проволка стальная", "проволока стальная"},
			{"овочные культуры", "овощные культуры"},
		} {
			if got := eng.FixWithOptions(tc.in, Options{Profile: prof}); got != tc.want {
				t.Errorf("profile=%v Fix(%q) = %q, want %q", prof, tc.in, got, tc.want)
			}
		}
		// Documented Zero-Harm trade-off: Layer-2 public names stay intact in lowercase too.
		for _, kept := range []string{
			"заявление умерова опубликовали утром",
			"интервью гади вышло вчера",
		} {
			if got := eng.FixWithOptions(kept, Options{Profile: prof}); got != kept {
				t.Errorf("profile=%v Fix(%q) = %q, want %q (documented Layer-2 public-name trade-off)", prof, kept, got, kept)
			}
		}
	}
	// Client-truncated fragments (wontfix) must stay outside the vocabulary and remain flagged as changed.
	for _, trunc := range []string{
		"председ", "специалис", "задержа", "возможнос",
		"прес", "систе", "органи", "спос",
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

	for _, w := range []string{"блэкаут", "блэкаута", "трансформер"} {
		if _, found := layer1[w]; !found {
			t.Errorf("expected Layer-1 form %q missing from model/unigrams.tsv.gz", w)
		}
		if !eng.InVocab(w) {
			t.Errorf("InVocab(%q) = false, want true", w)
		}
	}

	strictLayer2 := []string{
		// 8 newly added oblique/plural forms of блэкаут*
		"блэкауту", "блэкаутом", "блэкауте",
		"блэкауты", "блэкаутов", "блэкаутам", "блэкаутами", "блэкаутах",
		// 10 forms of безвиз* (9 new + безвизов)
		"безвиз", "безвиза", "безвизу", "безвизом", "безвизе",
		"безвизы", "безвизов", "безвизам", "безвизами", "безвизах",
		// 5 masculine singular forms of public surname умеров*
		"умеров", "умерова", "умерову", "умеровым", "умерове",
		// 1 invariable public given name гади
		"гади",
		// Displaced Layer-1 boundary form (freq=60)
		"возвращаем",
		// 80 newly added Layer-2 forms (+ pre-existing калимба = 81) from rulemma v0.8.2 (2026.12.12)
		"буддлея", "буддлеи", "буддлее", "буддлею", "буддлеей", "буддлей", "буддлеям", "буддлеями", "буддлеях",
		"калимба", "калимбы", "калимбе", "калимбу", "калимбой", "калимб", "калимбам", "калимбами", "калимбах",
		"катальпа", "катальпы", "катальпе", "катальпу", "катальпой", "катальп", "катальпам", "катальпами", "катальпах",
		"кордилина", "кордилины", "кордилине", "кордилину", "кордилиной", "кордилин", "кордилинам", "кордилинами", "кордилинах",
		"пилея", "пилеи", "пилее", "пилею", "пилеей", "пилей", "пилеям", "пилеями", "пилеях",
		"приспособа", "приспособы", "приспособе", "приспособу", "приспособой", "приспособ", "приспособам", "приспособами", "приспособах",
		"трансформера", "трансформеру", "трансформером", "трансформере",
		"трансформеры", "трансформеров", "трансформерам", "трансформерами", "трансформерах",
		"флизелин", "флизелина", "флизелину", "флизелином", "флизелине",
		"флизелины", "флизелинов", "флизелинам", "флизелинами", "флизелинах",
		"хойя", "хойи", "хойе", "хойю", "хойей", "хойям", "хойями", "хойях",
	}
	seen := make(map[string]struct{}, len(strictLayer2))
	for _, s := range strictLayer2 {
		if _, dup := seen[s]; dup {
			t.Fatalf("duplicate entry %q in strictLayer2 slice", s)
		}
		seen[s] = struct{}{}
	}
	if len(seen) != 106 {
		t.Fatalf("expected 106 unique Layer-2 forms (104 newly added + безвизов + калимба), got %d", len(seen))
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
