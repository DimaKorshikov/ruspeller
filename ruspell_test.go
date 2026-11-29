package ruspell

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func isTSVComment(line string) bool {
	return line == "#" || strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "##")
}

func TestGoldenLayout(t *testing.T) {
	eng := New()
	p := filepath.Join("tests", "golden", "golden_layout.tsv")
	f, err := os.Open(p)
	if err != nil {
		t.Fatalf("open %s: %v", p, err)
	}
	defer f.Close()

	enRuTotal, enRuOK := 0, 0
	ruEnTotal, ruEnOK := 0, 0
	zhTotal, zhBroken := 0, 0

	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || isTSVComment(line) {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			t.Fatalf("%s:%d: invalid row %q", p, lineNo, line)
		}
		input, expected, cat := parts[0], parts[1], parts[2]
		got := eng.FixLayout(input)
		switch {
		case strings.HasPrefix(cat, "zero_harm"):
			zhTotal++
			if got != expected {
				zhBroken++
				t.Errorf("[%s] Zero-Harm BROKEN: input=%q got=%q want=%q", cat, input, got, expected)
			}
		case strings.HasPrefix(cat, "layout_ru_en"):
			ruEnTotal++
			if got == expected {
				ruEnOK++
			} else {
				t.Errorf("[%s] RU->EN mismatch: input=%q got=%q want=%q", cat, input, got, expected)
			}
		default:
			enRuTotal++
			if got == expected {
				enRuOK++
			} else {
				t.Errorf("[%s] EN->RU mismatch: input=%q got=%q want=%q", cat, input, got, expected)
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if enRuTotal == 0 || ruEnTotal == 0 || zhTotal == 0 {
		t.Fatalf("missing test slices: en_ru=%d ru_en=%d zh=%d", enRuTotal, ruEnTotal, zhTotal)
	}
	t.Logf("GoldenLayout: EN->RU=%d/%d, RU->EN=%d/%d, zero_harm_broken=%d/%d",
		enRuOK, enRuTotal, ruEnOK, ruEnTotal, zhBroken, zhTotal)
}

func TestGoldenGuardrails(t *testing.T) {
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

	checkedHashtag := false
	rowCount := 0
	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || isTSVComment(line) {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			t.Fatalf("%s:%d: malformed row %q", p, lineNo, line)
		}
		input, expected, cat := parts[0], parts[1], parts[2]
		rowCount++
		if strings.HasPrefix(input, "#хэштег") {
			checkedHashtag = true
		}
		got := eng.Fix(input)
		if got != expected {
			t.Errorf("[%s] guardrail failed: input=%q got=%q want=%q", cat, input, got, expected)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if !checkedHashtag {
		t.Fatal("hashtag guardrail row was skipped as a comment instead of being tested")
	}
	if rowCount < 10 {
		t.Fatalf("expected >= 10 guardrail rows, got %d", rowCount)
	}
}

func TestWeightedErrorModel(t *testing.T) {
	cTrans := WeightedEditCost("првиет", "привет")
	cDist := WeightedEditCost("пжвиет", "привет")
	if !(cTrans < cDist) {
		t.Errorf("expected transposition (%v) < distant edit (%v)", cTrans, cDist)
	}

	cPhon := WeightedEditCost("карова", "корова")
	cFar := WeightedEditCost("кжрова", "корова")
	if !(cPhon < cFar) {
		t.Errorf("expected phonetic cost (%v) < distant cost (%v)", cPhon, cFar)
	}

	cKbd := WeightedEditCost("телеыон", "телефон")
	cUnrel := WeightedEditCost("тележон", "телефон")
	if !(cKbd < cUnrel) {
		t.Errorf("expected ЙЦУКЕН adjacent cost (%v) < unrelated cost (%v)", cKbd, cUnrel)
	}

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
		{"синхрафазатрон", "синхрофазотрон"},
		{"электросамакат", "электросамокат"},
		{"купить макита и сяоми", "купить макита и сяоми"},
		{"КУПИТЬ ТЕЛЕЫОН", "КУПИТЬ ТЕЛЕФОН"},
		{"пошел в могозин за малаком", "пошел в магазин за малаком"},
	}

	for _, tc := range cases {
		got := eng.Fix(tc.in)
		if got != tc.want {
			t.Errorf("Fix(%q) = %q, want %q", tc.in, got, tc.want)
		}
		// Idempotence check: fixing an already-fixed string must be a no-op
		if again := eng.Fix(got); again != got {
			t.Errorf("Fix not idempotent: Fix(%q) = %q != %q", got, again, got)
		}
	}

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

// Regression test for audit finding #3: ProfileBalanced must NOT corrupt known valid words,
// and Confidence must NOT depend on MaxCandidates.
func TestProfileBalancedZeroHarmAndConfidenceStability(t *testing.T) {
	eng := NewWithUnigrams(map[string]uint32{
		"корова": 99999,
		"корона": 100,
		"короба": 90,
	}, nil)

	optsBal := Options{Profile: ProfileBalanced}
	if got := eng.FixWithOptions("корова", optsBal); got != "корова" {
		t.Fatalf("ProfileBalanced corrupted valid word: got %q, want %q", got, "корова")
	}
	if got := eng.FixWithOptions("корона", optsBal); got != "корона" {
		t.Fatalf("ProfileBalanced corrupted valid word: got %q, want %q", got, "корона")
	}

	// Confidence must stay identical regardless of MaxCandidates
	r1 := eng.CheckWithOptions("карова", Options{MaxCandidates: 1})
	r5 := eng.CheckWithOptions("карова", Options{MaxCandidates: 5})
	if len(r1.Corrections) != 1 || len(r5.Corrections) != 1 {
		t.Fatalf("expected 1 correction, got r1=%d r5=%d", len(r1.Corrections), len(r5.Corrections))
	}
	if r1.Corrections[0].Confidence != r5.Corrections[0].Confidence {
		t.Errorf("Confidence changed with MaxCandidates: max=1 gave %v, max=5 gave %v",
			r1.Corrections[0].Confidence, r5.Corrections[0].Confidence)
	}
}

// Regression test for audit finding #4: clause-scoped layout & FixLayout skips overrides.
func TestLayoutClauseScopeAndOverridesIsolation(t *testing.T) {
	eng := New().WithOverrides(map[string]string{"зеленый": "синий"})

	// Newline/sentence boundary must stop short-token layout promotion ("ось z" stays "ось z")
	in := "ghbdtn.\nНа рисунке ось z"
	want := "привет.\nНа рисунке ось z"
	if got := eng.FixLayout(in); got != want {
		t.Errorf("FixLayout(%q) = %q, want %q", in, got, want)
	}

	// FixLayout must NOT trigger spelling overrides
	if got := eng.FixLayout("зеленый"); got != "зеленый" {
		t.Errorf("FixLayout applied spelling override: got %q, want %q", got, "зеленый")
	}
	if got := eng.Fix("зеленый"); got != "синий" {
		t.Errorf("Fix should apply override: got %q, want %q", got, "синий")
	}
}

// Regression test for audit finding #5: deterministic ranking across repeated rebuilds
// and Zero-Harm tie abstention in ProfileSafe.
func TestDeterministicTieBreaking(t *testing.T) {
	baseDict := map[string]uint32{
		"котиками": 100,
		"китиками": 100,
		"кротами":  100,
		"крестами": 100,
	}
	for iter := 0; iter < 50; iter++ {
		eng := NewWithUnigrams(baseDict, nil)

		// ProfileSafe: exact tie -> abstain from auto-replacing, deterministic Candidates order
		resSafe := eng.Check("кутиками")
		if resSafe.Changed || resSafe.Corrected != "кутиками" {
			t.Fatalf("iter %d: ProfileSafe auto-replaced exact tie -> %q", iter, resSafe.Corrected)
		}
		if len(resSafe.Corrections) != 1 || len(resSafe.Corrections[0].Candidates) < 2 {
			t.Fatalf("iter %d: expected tied candidates, got %+v", iter, resSafe.Corrections)
		}
		if resSafe.Corrections[0].Candidates[0] != "китиками" || resSafe.Corrections[0].Candidates[1] != "котиками" {
			t.Fatalf("iter %d: nondeterministic candidate order: %v", iter, resSafe.Corrections[0].Candidates)
		}

		// ProfileBalanced: deterministic lexicographical winner in 50/50 rebuilds
		gotBal := eng.FixWithOptions("кутиками", Options{Profile: ProfileBalanced})
		if gotBal != "китиками" {
			t.Fatalf("iter %d: ProfileBalanced nondeterministic tie pick: got %q, want %q", iter, gotBal, "китиками")
		}
	}
}

func TestSpellerOptionsAndRepeatWords(t *testing.T) {
	eng := NewWithUnigrams(map[string]uint32{
		"поехал":  20000,
		"полетел": 15000,
		"кипр":    10000,
		"москва":  90000,
	}, nil)

	opts := Options{FindRepeatWords: true}
	res := eng.CheckWithOptions("я полетел на на Кипр", opts)
	if len(res.Corrections) != 1 || res.Corrections[0].Code != ErrorRepeatWord || res.Corrections[0].Kind != KindRepeat {
		t.Fatalf("expected repeat word detection, got %+v", res.Corrections)
	}

	optsUpper := Options{IgnoreUppercase: true}
	if got := eng.FixWithOptions("Поехал в ВПКЛЩЛЩВ.", optsUpper); got != "Поехал в ВПКЛЩЛЩВ." {
		t.Errorf("IgnoreUppercase failed: %q", got)
	}

	optsLat := Options{IgnoreLatin: true}
	if got := eng.FixWithOptions("ghbdtn vbh", optsLat); got != "ghbdtn vbh" {
		t.Errorf("IgnoreLatin failed: %q", got)
	}

	maskOpts := OptionsFromSpellerMask(OptIgnoreDigits | OptIgnoreURLs | OptFindRepeatWords | OptIgnoreUppercase)
	if maskOpts.CheckDigits || maskOpts.CheckURLs || !maskOpts.FindRepeatWords || !maskOpts.IgnoreUppercase {
		t.Errorf("unexpected OptionsFromSpellerMask: %+v", maskOpts)
	}
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Regression tests for audit findings #1 (clone LoadTable model loss) & #2 (strict manifest/Load errors).
func TestStrictLoadManifestAndCloneLoadTable(t *testing.T) {
	// Missing directory must fail
	if _, err := Load("/nonexistent-ruspell-model-dir-xyz"); err == nil {
		t.Fatal("Load on nonexistent directory must return an error")
	}
	// Empty MemoryFS must fail
	if _, err := LoadMemory(map[string][]byte{}); err == nil {
		t.Fatal("LoadMemory on empty map must return ErrEmptyModelSource")
	}

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write([]byte("телефон\t50000\nпрограмма\t40000\nмакета\t10000\n"))
	_ = gz.Close()
	uniBytes := gzBuf.Bytes()
	uniHash := sha256Hex(uniBytes)

	// Invalid engine_min_version=99.9.9 must fail
	badVerManifest, _ := json.Marshal(Manifest{
		SchemaVersion:    1,
		ModelVersion:     "2026.11.1",
		EngineMinVersion: "99.9.9",
		Files:            map[string]string{"unigrams": "unigrams.tsv.gz"},
		Counts:           map[string]int{"unigrams": 3},
		SHA256:           map[string]string{"unigrams.tsv.gz": uniHash},
	})
	if _, err := LoadMemory(map[string][]byte{
		"manifest.json":   badVerManifest,
		"unigrams.tsv.gz": uniBytes,
	}); err == nil {
		t.Fatal("expected error for engine_min_version=99.9.9")
	}

	// Wrong SHA-256 must fail
	badHashManifest, _ := json.Marshal(Manifest{
		SchemaVersion:    1,
		ModelVersion:     "2026.11.1",
		EngineMinVersion: "0.1.0",
		Files:            map[string]string{"unigrams": "unigrams.tsv.gz"},
		Counts:           map[string]int{"unigrams": 3},
		SHA256:           map[string]string{"unigrams.tsv.gz": strings.Repeat("0", 64)},
	})
	if _, err := LoadMemory(map[string][]byte{
		"manifest.json":   badHashManifest,
		"unigrams.tsv.gz": uniBytes,
	}); err == nil {
		t.Fatal("expected error for SHA-256 mismatch")
	}

	// Wrong count must fail
	badCountManifest, _ := json.Marshal(Manifest{
		SchemaVersion:    1,
		ModelVersion:     "2026.11.1",
		EngineMinVersion: "0.1.0",
		Files:            map[string]string{"unigrams": "unigrams.tsv.gz"},
		Counts:           map[string]int{"unigrams": 999},
		SHA256:           map[string]string{"unigrams.tsv.gz": uniHash},
	})
	if _, err := LoadMemory(map[string][]byte{
		"manifest.json":   badCountManifest,
		"unigrams.tsv.gz": uniBytes,
	}); err == nil {
		t.Fatal("expected error for manifest count mismatch")
	}

	// Valid complete manifest succeeds
	goodManifest, _ := json.Marshal(Manifest{
		SchemaVersion:    1,
		ModelVersion:     "2026.11.1",
		EngineMinVersion: "0.1.0",
		Files:            map[string]string{"unigrams": "unigrams.tsv.gz"},
		Counts:           map[string]int{"unigrams": 3},
		SHA256:           map[string]string{"unigrams.tsv.gz": uniHash},
	})
	base, err := LoadMemory(map[string][]byte{
		"manifest.json":   goodManifest,
		"unigrams.tsv.gz": uniBytes,
	})
	if err != nil {
		t.Fatalf("LoadMemory valid failed: %v", err)
	}

	// Regression #1: calling LoadTable through a WithWhitelist clone MUST preserve base unigrams!
	tenantA := base.WithWhitelist("макита")
	tenantB := base.WithOverrides(map[string]string{"макита": "Makita"})

	if err := tenantA.LoadTable("valid_words.tsv", []byte("сяоми\nрофлит\n")); err != nil {
		t.Fatalf("tenantA.LoadTable failed: %v", err)
	}
	if st := base.Stats(); st.Unigrams != 3 || st.ValidWords != 5 {
		t.Fatalf("base lost unigrams after clone LoadTable: %+v", st)
	}
	if got := base.Fix("телеыон"); got != "телефон" {
		t.Fatalf("base failed after clone LoadTable: got %q", got)
	}
	if got := tenantA.Fix("макита"); got != "макита" {
		t.Errorf("tenantA whitelist failed: %q", got)
	}
	if got := tenantB.Fix("макита"); got != "Makita" {
		t.Errorf("tenantB override failed: %q", got)
	}

	// Failed LoadTable must keep previous working snapshot intact (rollback-safe)
	if err := base.LoadTable("unigrams.tsv.gz", []byte{0x1f, 0x8b, 0x00, 0x99}); err == nil {
		t.Fatal("expected error for corrupted gzip LoadTable")
	}
	if st := base.Stats(); st.Unigrams != 3 {
		t.Fatalf("corrupted LoadTable damaged working model: %+v", st)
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
		_ = tenantA.LoadTable("valid_words.tsv", []byte("сяоми\nрофлит\nвайб\n"))
	}()
	wg.Wait()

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

// TestBundledModelGate verifies the real shipped 3-layer model/ directory:
// manifest integrity, opposing anti-typo checks (golden_typos.tsv),
// Zero-Harm protection (golden_zero_harm.tsv), and idempotence Fix(Fix(x)) == Fix(x).
func TestBundledModelGate(t *testing.T) {
	eng, err := Load("model")
	if err != nil {
		t.Fatalf("Load(\"model\") failed: %v", err)
	}
	st := eng.Stats()
	if st.Unigrams < 50000 || st.ValidWords < 2000000 {
		t.Fatalf("unexpected bundled model stats: %+v", st)
	}
	if eng.Manifest() == nil || eng.Manifest().SchemaVersion != ModelSchemaVersion {
		t.Fatalf("missing or invalid manifest: %+v", eng.Manifest())
	}

	// Opposing check 1: real common typos MUST NOT be valid words and MUST be fixed
	runGoldenFile := func(relPath string) int {
		f, err := os.Open(relPath)
		if err != nil {
			t.Fatalf("open %s: %v", relPath, err)
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		lineNo, rows := 0, 0
		for sc.Scan() {
			lineNo++
			line := strings.TrimSpace(sc.Text())
			if line == "" || isTSVComment(line) {
				continue
			}
			parts := strings.Split(line, "\t")
			if len(parts) < 3 {
				t.Fatalf("%s:%d: malformed row %q", relPath, lineNo, line)
			}
			input, want, cat := parts[0], parts[1], parts[2]
			rows++
			got := eng.Fix(input)
			if got != want {
				t.Errorf("%s [%s]: Fix(%q) = %q, want %q", relPath, cat, input, got, want)
			}
			if again := eng.Fix(got); again != got {
				t.Errorf("%s [%s]: non-idempotent Fix(%q) = %q", relPath, cat, got, again)
			}
		}
		if err := sc.Err(); err != nil {
			t.Fatal(err)
		}
		return rows
	}

	if n := runGoldenFile(filepath.Join("tests", "golden", "golden_typos.tsv")); n < 15 {
		t.Fatalf("expected >= 15 rows in golden_typos.tsv, got %d", n)
	}
	if n := runGoldenFile(filepath.Join("tests", "golden", "golden_zero_harm.tsv")); n < 12 {
		t.Fatalf("expected >= 12 rows in golden_zero_harm.tsv, got %d", n)
	}
	t.Logf("BundledModelGate OK: version=%s unigrams=%d valid_words=%d delete_keys=%d",
		st.ModelVersion, st.Unigrams, st.ValidWords, st.DeleteKeys)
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
