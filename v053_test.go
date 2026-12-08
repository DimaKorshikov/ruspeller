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
	v053ModelOnce sync.Once
	v053ModelEng  *Engine
	v053ModelErr  error
)

func loadV053Model(t *testing.T) *Engine {
	t.Helper()
	v053ModelOnce.Do(func() {
		v053ModelEng, v053ModelErr = Load("model")
	})
	if v053ModelErr != nil {
		t.Fatalf("Load(model): %v", v053ModelErr)
	}
	return v053ModelEng
}

// TestV053CompoundLexiconSurnamesAndRulemmaSync guards all v0.5.3 (model 2026.12.9)
// dictionary additions in both Safe and Balanced profiles:
//   - Compound medical, veterinary & educational nouns absent from OpenCorpora 2015
//     (медуниверситет*, травмпункт*, медвуз*, медколледж*, ветклиника*, онкоцентр*, ...).
//   - Well-attested public surnames strictly in Layer 2 valid_words (турлов*, бернем*).
//   - Curated modern Russian lexicon sync with rulemma v0.8.0 (2026.12.10).
//   - Positive typo/split controls remain intact (no over-protection regressions).
func TestV053CompoundLexiconSurnamesAndRulemmaSync(t *testing.T) {
	eng := loadV053Model(t)

	keepBothProfiles := []string{
		// Real feedback Zero-Harm false positives (isolated & sentence context)
		"медуниверситет",
		"медуниверситета",
		"медуниверситету",
		"медуниверситетом",
		"медуниверситете",
		"медуниверситеты",
		"Профессор медуниверситета выступил на конференции",
		"травмпункт",
		"травмпункта",
		"травмпункте",
		"травмпунктом",
		"травмпункты",
		"За неделю в травмпункт областной больницы обратились 390 пациентов",
		// Related attested medical, veterinary & educational compounds
		"медвуз",
		"медвуза",
		"медвузы",
		"медвузов",
		"медколледж",
		"медколледжа",
		"медколледжем",
		"медколледжей",
		"педколледж",
		"педколледжей",
		"агроуниверситет",
		"агроуниверситета",
		"техуниверситет",
		"техуниверситета",
		"ветклиника",
		"ветклиники",
		"ветклинику",
		"ветстанция",
		"ветстанции",
		"стоматклиника",
		"онкоцентр",
		"онкоцентра",
		"кардиоцентр",
		"кардиоцентра",
		"психдиспансер",
		"наркодиспансер",
		"медкарта",
		"медкарты",
		"медсправка",
		"медсправок",
		"медстраховка",
		"медстраховок",
		"медорганизация",
		"медорганизаций",
		"санпропускник",
		"санпропускника",
		// Well-attested public surnames (Layer 2 only, including sentence-initial TitleCase)
		"турлов",
		"турлова",
		"турлову",
		"турловым",
		"турлове",
		"Турлов не видит существенного риска делистинга",
		"бернем",
		"бернема",
		"бернему",
		"бернемом",
		"бернеме",
		"Бернем предложил новый план благоустройства",
		// rulemma v0.8.0 (2026.12.10) modern lexicon sync
		"биотин",
		"биотина",
		"пребиотик",
		"пребиотики",
		"пробиотик",
		"пробиотиков",
		"синбиотик",
		"симбиотик",
		"постбиотик",
		"метабиотик",
		"эубиотик",
		"психобиотик",
		"деним",
		"денима",
		"бакля",
		"баклей",
		"алоказия",
		"алоказий",
		"инфузий",
		"анимаций",
		"запеканий",
		"полосить",
		"полосит",
		"синтетически",
		"климатически",
		"направленно",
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

	// Verify exact InVocab membership for key new paradigms
	mustInVocab := []string{
		"медуниверситет", "медуниверситета", "медуниверситетах",
		"травмпункт", "травмпункта", "травмпунктах",
		"медвуз", "медвуза", "медвузы",
		"медколледж", "медколледжем", "медколледжей",
		"педколледж", "агроуниверситет", "техуниверситет",
		"ветклиника", "ветклиник", "ветстанция", "ветстанций",
		"стоматклиника", "онкоцентр", "кардиоцентр",
		"психдиспансер", "наркодиспансер",
		"медкарта", "медсправка", "медсправок", "медстраховка", "медстраховок",
		"медорганизация", "медорганизаций", "санпропускник",
		"турлов", "турлова", "бернем", "бернема",
		"биотин", "пробиотики", "метабиотик", "деним", "бакля", "алоказия", "полосит", "направленно",
	}
	for _, w := range mustInVocab {
		if !eng.InVocab(w) {
			t.Errorf("InVocab(%q) = false, want true", w)
		}
	}

	// Positive control: standard typos, splits, and truncated tokens still get fixed cleanly,
	// and Layer-2-only surnames never hijack ordinary words ("туров", "берем").
	for _, prof := range profiles {
		for _, tc := range []struct{ in, want string }{
			{"туров", "туров"},
			{"берем", "берем"},
			{"купитьтелефон", "купить телефон"},
			{"макасины для девочки", "мокасины для девочки"},
			{"овочные культуры", "овощные культуры"},
			{"автомобил", "автомобиль"},
			{"представител", "представитель"},
		} {
			if got := eng.FixWithOptions(tc.in, Options{Profile: prof}); got != tc.want {
				t.Errorf("profile=%v Fix(%q) = %q, want %q", prof, tc.in, got, tc.want)
			}
		}
		// Documented Zero-Harm trade-off: Layer-2 surname protection intentionally keeps
		// lowercase matches intact even in typo-like phrases (never rewriting them to берем/туров).
		for _, kept := range []string{
			"мы бернем два билета",
			"продажа турлов в мае",
		} {
			if got := eng.FixWithOptions(kept, Options{Profile: prof}); got != kept {
				t.Errorf("profile=%v Fix(%q) = %q, want %q (documented Layer-2 surname trade-off)", prof, kept, got, kept)
			}
		}
	}

	// Verify all 10 newly added surname forms reside strictly in Layer 2 valid_words,
	// never inside Layer 1 model/unigrams.tsv.gz (cannot become SymSpell correction targets).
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
	for _, s := range []string{
		"турлов", "турлова", "турлову", "турловым", "турлове",
		"бернем", "бернема", "бернему", "бернемом", "бернеме",
	} {
		if _, found := layer1[s]; found {
			t.Errorf("surname form %q leaked into Layer 1 unigrams.tsv.gz", s)
		}
		if !eng.InVocab(s) {
			t.Errorf("surname form %q missing from Layer 2 valid_words", s)
		}
	}
}
