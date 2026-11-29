package ruspell

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestGoldenLayout(t *testing.T) {
	eng := New()
	p := filepath.Join("tests", "golden", "golden_layout.tsv")
	f, err := os.Open(p)
	if err != nil {
		t.Fatalf("open %s: %v", p, err)
	}
	defer f.Close()

	total, layoutTotal, layoutOK := 0, 0, 0
	zhTotal, zhBroken := 0, 0

	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			t.Fatalf("%s:%d: invalid row %q", p, lineNo, line)
		}
		input, expected, cat := parts[0], parts[1], parts[2]
		got := eng.FixLayout(input)
		total++
		if strings.HasPrefix(cat, "zero_harm") {
			zhTotal++
			if got != expected {
				zhBroken++
				t.Errorf("[%s] Zero-Harm BROKEN: input=%q got=%q want=%q", cat, input, got, expected)
			}
		} else {
			layoutTotal++
			if got == expected {
				layoutOK++
			} else {
				t.Errorf("[%s] Layout mismatch: input=%q got=%q want=%q", cat, input, got, expected)
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if total == 0 {
		t.Fatal("empty golden_layout.tsv")
	}
	t.Logf("GoldenLayout: layout=%d/%d, zero_harm_broken=%d/%d", layoutOK, layoutTotal, zhBroken, zhTotal)
}

func TestGoldenGuardrails(t *testing.T) {
	// Include a realistic typo dictionary + modern Russian valid words
	eng := NewWithUnigrams(
		map[string]uint32{
			"кабель": 5000, "видеокарта": 4000, "артикул": 3000, "век": 8000,
			"ноутбук": 7000, "селлер": 1500, "маркетплейсе": 2000, "кэшбэком": 1200,
			"вайбовые": 800, "видосы": 1200, "промпты": 1500, "нейросети": 3000,
			"привет": 10000, "телефон": 12000, "программа": 9000, "магазин": 11000,
		},
		[]string{"про", "на"},
	)

	p := filepath.Join("tests", "golden", "golden_guardrails.tsv")
	f, err := os.Open(p)
	if err != nil {
		t.Fatalf("open %s: %v", p, err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		input, expected, cat := parts[0], parts[1], parts[2]
		got := eng.Fix(input)
		if got != expected {
			t.Errorf("[%s] guardrail failed: input=%q got=%q want=%q", cat, input, got, expected)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestWeightedErrorModel(t *testing.T) {
	// Transposition should be cheaper than generic 2-edit or distant substitution
	cTrans := WeightedEditCost("првиет", "привет")
	cDist := WeightedEditCost("пжвиет", "привет")
	if !(cTrans < cDist) {
		t.Errorf("expected transposition (%v) < distant edit (%v)", cTrans, cDist)
	}

	// Phonetic substitution (о/а) should be cheaper than distant substitution (о/ж)
	cPhon := WeightedEditCost("карова", "корова")
	cFar := WeightedEditCost("кжрова", "корова")
	if !(cPhon < cFar) {
		t.Errorf("expected phonetic cost (%v) < distant cost (%v)", cPhon, cFar)
	}

	// ЙЦУКЕН adjacent key miss (ы next to ф/а/в? о/л/р/т -> телеыон/телефон: ф-ы adjacent!)
	cKbd := WeightedEditCost("телеыон", "телефон")
	cUnrel := WeightedEditCost("тележон", "телефон")
	if !(cKbd < cUnrel) {
		t.Errorf("expected ЙЦУКЕН adjacent cost (%v) < unrelated cost (%v)", cKbd, cUnrel)
	}

	// Double-letter deletion/insertion ("програма" -> "программа", "караввай" -> "каравай")
	cDouble := WeightedEditCost("програма", "программа")
	if cDouble > 0.55 {
		t.Errorf("expected double-letter cost <= 0.55, got %v", cDouble)
	}
}

func TestSymSpellTyposAndZeroHarm(t *testing.T) {
	unigrams := map[string]uint32{
		"привет":         50000,
		"телефон":        80000,
		"корова":         20000,
		"велосипед":      30000,
		"каравай":        8000,
		"программа":      60000,
		"синхрофазотрон": 5000,
		"магазин":        70000,
		"купить":         90000,
		"макета":         10000,
		"молоко":         45000,
		"электросамокат": 15000,
	}
	validOnly := []string{"макита", "сяоми"}

	eng := NewWithUnigrams(unigrams, validOnly)

	cases := []struct {
		in   string
		want string
	}{
		{"Првиет, хочу купить телеыон!", "Привет, хочу купить телефон!"},
		{"карова и велоспед", "корова и велосипед"},
		{"караввай и програма", "каравай и программа"},
		{"синхрафазатрон", "синхрофазотрон"}, // 2 edits across 14 runes (tests prefixLen=7 theorem!)
		{"электросамакат", "электросамокат"}, // edit beyond prefixLen=7 (tests suffix match!)
		{"купить макита и сяоми", "купить макита и сяоми"}, // Zero-Harm: valid-only brands untouched!
		{"КУПИТЬ ТЕЛЕЫОН", "КУПИТЬ ТЕЛЕФОН"}, // Case preservation
		{"пошел в могозин за малаком", "пошел в магазин за малаком"}, // "малаком" not in small dict -> untouched
	}

	for _, tc := range cases {
		got := eng.Fix(tc.in)
		if got != tc.want {
			t.Errorf("Fix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Verify structured Check coordinates and Yandex.Speller-compatible fields
	res := eng.Check("Привет\nсинхрафазатрон")
	if !res.Changed || len(res.Corrections) != 1 {
		t.Fatalf("expected 1 correction, got %+v", res)
	}
	c := res.Corrections[0]
	if c.Code != ErrorUnknownWord || c.Kind != KindTypo || c.Row != 1 || c.Col != 0 || c.Pos != 7 || c.Len != 14 {
		t.Errorf("unexpected correction metadata: %+v", c)
	}
	if len(c.Candidates) == 0 || c.Candidates[0] != "синхрофазотрон" {
		t.Errorf("unexpected candidates: %+v", c.Candidates)
	}
}

func TestSpellerOptionsAndRepeatWords(t *testing.T) {
	eng := NewWithUnigrams(map[string]uint32{
		"поехал":  20000,
		"полетел": 15000,
		"кипр":    10000,
		"москва":  90000,
	}, nil)

	// Repeat word detection
	opts := Options{FindRepeatWords: true}
	res := eng.CheckWithOptions("я полетел на на Кипр", opts)
	if len(res.Corrections) != 1 || res.Corrections[0].Code != ErrorRepeatWord || res.Corrections[0].Kind != KindRepeat {
		t.Fatalf("expected repeat word detection, got %+v", res.Corrections)
	}

	// IgnoreUppercase protects ALL-CAPS gibberish
	optsUpper := Options{IgnoreUppercase: true}
	if got := eng.FixWithOptions("Поехал в ВПКЛЩЛЩВ.", optsUpper); got != "Поехал в ВПКЛЩЛЩВ." {
		t.Errorf("IgnoreUppercase failed: %q", got)
	}

	// IgnoreLatin disables EN->RU layout conversion
	optsLat := Options{IgnoreLatin: true}
	if got := eng.FixWithOptions("ghbdtn vbh", optsLat); got != "ghbdtn vbh" {
		t.Errorf("IgnoreLatin failed: %q", got)
	}

	// Speller bitmask helper compatibility
	maskOpts := OptionsFromSpellerMask(OptIgnoreDigits | OptIgnoreURLs | OptFindRepeatWords | OptIgnoreUppercase)
	if maskOpts.CheckDigits || maskOpts.CheckURLs || !maskOpts.FindRepeatWords || !maskOpts.IgnoreUppercase {
		t.Errorf("unexpected OptionsFromSpellerMask: %+v", maskOpts)
	}
}

func TestZeroCopyOverlaysAndLoadMemoryTable(t *testing.T) {
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write([]byte("телефон\t50000\nпрограмма\t40000\nмакета\t10000\n"))
	_ = gz.Close()

	manifestJSON := `{"schema_version":1,"model_version":"2026.11.1","engine_min_version":"0.1.0","files":{"unigrams":"unigrams.tsv.gz"}}`
	base, err := LoadMemory(map[string][]byte{
		"manifest.json":   []byte(manifestJSON),
		"unigrams.tsv.gz": gzBuf.Bytes(),
	})
	if err != nil {
		t.Fatalf("LoadMemory failed: %v", err)
	}
	if st := base.Stats(); st.Unigrams != 3 || st.ModelVersion != "2026.11.1" {
		t.Fatalf("unexpected stats: %+v", st)
	}

	// Zero-copy tenant clones must stay isolated from each other and from base
	tenantA := base.WithWhitelist("макита")
	tenantB := base.WithOverrides(map[string]string{"макита": "Makita"})

	if got := base.Fix("макита"); got != "макета" {
		t.Errorf("base should fix unknown макита->макета when not whitelisted, got %q", got)
	}
	if got := tenantA.Fix("макита"); got != "макита" {
		t.Errorf("tenantA whitelist failed, got %q", got)
	}
	if got := tenantB.Fix("макита"); got != "Makita" {
		t.Errorf("tenantB override failed, got %q", got)
	}

	// Concurrent reads + LoadTable under -race
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = base.Fix("телеыон ghbdtn")
				_ = tenantA.Fix("макита телеыон")
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = base.LoadTable("valid_words.tsv", []byte("сяоми\nрофлит\n"))
	}()
	wg.Wait()

	// FixBatch concurrency test
	inputs := make([]string, 300)
	for i := range inputs {
		inputs[i] = "ghbdtn телеыон"
	}
	outs := base.FixBatch(inputs, 4)
	for i, o := range outs {
		if o != "привет телефон" {
			t.Fatalf("FixBatch[%d] = %q, want %q", i, o, "привет телефон")
		}
	}
}

func TestConvertLayoutRoundTrip(t *testing.T) {
	if got := ConvertENToRU("ghbdtn"); got != "привет" {
		t.Fatalf("ConvertENToRU(ghbdtn) = %q", got)
	}
	if got := ConvertRUToEN("привет"); got != "ghbdtn" {
		t.Fatalf("ConvertRUToEN(привет) = %q", got)
	}
}

func BenchmarkFixLayout(b *testing.B) {
	eng := New()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = eng.FixLayout("ghbdtn vbh regbnm xiaomi bosch iphone")
	}
}

func BenchmarkSymSpellTypo(b *testing.B) {
	eng := NewWithUnigrams(map[string]uint32{
		"привет": 50000, "телефон": 80000, "корова": 20000, "велосипед": 30000,
		"программа": 60000, "синхрофазотрон": 5000, "магазин": 70000, "купить": 90000,
	}, nil)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = eng.Fix("првиет купить телеыон синхрафазатрон")
	}
}
