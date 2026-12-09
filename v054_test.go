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
	v054ModelOnce sync.Once
	v054ModelEng  *Engine
	v054ModelErr  error
)

func loadV054Model(t *testing.T) *Engine {
	t.Helper()
	v054ModelOnce.Do(func() {
		v054ModelEng, v054ModelErr = Load("model")
	})
	if v054ModelErr != nil {
		t.Fatalf("Load(model): %v", v054ModelErr)
	}
	return v054ModelEng
}

// TestV054ColloquialCompoundsAndPublicNames guards all v0.5.4 (model 2026.12.10)
// dictionary additions in both Safe and Balanced profiles:
//   - Modern colloquial Russian noun воздухан* (10 forms) absent from OpenCorpora 2015.
//   - Compound -сбережени- / -сберегающ- nouns and adjectives (здоровьесбережение*,
//     семьесбережение*, народосбережение*, теплосбережение*, водосбережение*,
//     природосбережение* and matching -сберегающий* paradigms).
//   - Well-attested invariable public names strictly in Layer 2 valid_words (филиппо, тимати).
//   - Positive typo/split/truncation controls remain intact (no over-protection regressions).
func TestV054ColloquialCompoundsAndPublicNames(t *testing.T) {
	eng := loadV054Model(t)

	keepBothProfiles := []string{
		// Real feedback Zero-Harm false positives (isolated, inflected & headline context)
		"воздухан",
		"воздухана",
		"воздухану",
		"воздуханом",
		"воздухане",
		"воздуханы",
		"воздуханов",
		"воздуханам",
		"воздуханами",
		"воздуханах",
		"В обсуждении классической пьесы героя назвали воздуханом",
		"здоровьесбережение",
		"здоровьесбережения",
		"здоровьесбережению",
		"здоровьесбережением",
		"здоровьесбережении",
		"здоровьесберегающий",
		"здоровьесберегающая",
		"здоровьесберегающее",
		"здоровьесберегающие",
		"здоровьесберегающих",
		"здоровьесберегающим",
		"здоровьесберегающей",
		"здоровьесберегающую",
		"здоровьесберегающего",
		"здоровьесберегающем",
		"Программа здоровьесбережения школьников стартует осенью",
		// Related attested -сбережени- / -сберегающ- compounds (incl. семьесбережения split)
		"семьесбережение",
		"семьесбережения",
		"семьесбережению",
		"семьесбережением",
		"семьесбережении",
		"семьесберегающий",
		"семьесберегающие",
		"семьесберегающих",
		"Меры семьесбережения обсудили на региональном форуме",
		"народосбережение",
		"народосбережения",
		"народосбережению",
		"народосбережением",
		"народосбережении",
		"народосберегающий",
		"народосберегающие",
		"народосберегающих",
		"теплосбережение",
		"теплосбережения",
		"теплосбережению",
		"теплосберегающий",
		"теплосберегающая",
		"теплосберегающей",
		"теплосберегающие",
		"водосбережение",
		"водосбережения",
		"водосберегающий",
		"водосберегающих",
		"природосбережение",
		"природосбережения",
		// Well-attested invariable public names (strictly Layer 2, incl. sentence-initial TitleCase)
		"филиппо",
		"Филиппо: разговор Макрона и Бернема указывает на стремление к эскалации",
		"тимати",
		"Тимати, Басков и Билан выступили на концерте",
		// rulemma v0.8.1 (2026.12.11) modern lexicon sync control (мист*)
		"мист",
		"миста",
		"мисты",
		"мистов",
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

	mustInVocab := []string{
		"воздухан", "воздухана", "воздухане", "воздуханами", "воздуханах",
		"здоровьесбережение", "здоровьесбережения", "здоровьесбережении",
		"здоровьесберегающий", "здоровьесберегающею", "здоровьесберегающих",
		"семьесбережение", "семьесбережения", "семьесберегающих",
		"народосбережение", "народосбережения", "народосберегающих",
		"теплосбережение", "теплосбережения", "теплосберегающей",
		"водосбережение", "водосбережения", "водосберегающих",
		"природосбережение", "природосбережения",
		"филиппо", "тимати",
		"мист", "миста", "мистах",
	}
	for _, w := range mustInVocab {
		if !eng.InVocab(w) {
			t.Errorf("InVocab(%q) = false, want true", w)
		}
	}

	// Positive controls: standard typos, splits, and client-truncated tokens remain handled,
	// and Layer-2 additions never hijack existing valid words ("филиппа", "тимоти", "воздуха").
	for _, prof := range profiles {
		for _, tc := range []struct{ in, want string }{
			{"филипп", "филипп"},
			{"филиппа", "филиппа"},
			{"тимоти", "тимоти"},
			{"воздуха", "воздуха"},
			{"купитьтелефон", "купить телефон"},
			{"проволка стальная", "проволока стальная"},
			{"овочные культуры", "овощные культуры"},
			{"докумен", "документ"},
			{"источни", "источник"},
			{"результа", "результат"},
			{"первы", "первый"},
		} {
			if got := eng.FixWithOptions(tc.in, Options{Profile: prof}); got != tc.want {
				t.Errorf("profile=%v Fix(%q) = %q, want %q", prof, tc.in, got, tc.want)
			}
		}
		// Documented Zero-Harm trade-off: Layer-2 invariable public names stay intact in
		// lowercase contexts as well (never rewritten to филиппа / тимоти).
		for _, kept := range []string{
			"книга филиппо лежит на столе",
			"интервью тимати вышло вчера",
		} {
			if got := eng.FixWithOptions(kept, Options{Profile: prof}); got != kept {
				t.Errorf("profile=%v Fix(%q) = %q, want %q (documented Layer-2 public-name trade-off)", prof, kept, got, kept)
			}
		}
	}

	// Verify all 107 newly added v0.5.4 forms plus all 10 rulemma 2026.12.11 мист* forms
	// (117 forms total) reside strictly in Layer 2 valid_words, never inside Layer 1
	// model/unigrams.tsv.gz (cannot become SymSpell correction targets).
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
	var allLayer2 []string
	allLayer2 = append(allLayer2, "филиппо", "тимати")
	for _, suf := range []string{"", "а", "у", "ом", "е", "ы", "ов", "ам", "ами", "ах"} {
		allLayer2 = append(allLayer2, "воздухан"+suf)
		allLayer2 = append(allLayer2, "мист"+suf)
	}
	nounEndings := []string{"е", "я", "ю", "ем", "и"}
	for _, stem := range []string{
		"здоровьесбережени",
		"семьесбережени",
		"народосбережени",
		"теплосбережени",
		"водосбережени",
		"природосбережени",
	} {
		for _, suf := range nounEndings {
			allLayer2 = append(allLayer2, stem+suf)
		}
	}
	adjEndings := []string{"ий", "ая", "ее", "ие", "его", "ей", "ею", "их", "ему", "им", "ими", "ем", "ую"}
	for _, stem := range []string{
		"здоровьесберегающ",
		"семьесберегающ",
		"народосберегающ",
		"теплосберегающ",
		"водосберегающ",
	} {
		for _, suf := range adjEndings {
			allLayer2 = append(allLayer2, stem+suf)
		}
	}
	if len(allLayer2) != 117 {
		t.Fatalf("expected 117 Layer-2 forms (107 new + 10 мист*), got %d", len(allLayer2))
	}
	for _, s := range allLayer2 {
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
