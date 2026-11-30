package ruspell

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

	// Concurrent reads + LoadTable under -race (verifying writer errors and consistent outputs)
	var wg sync.WaitGroup
	errCh := make(chan error, 1)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if got := base.Fix("телеыон ghbdtn"); got != "телефон привет" {
					t.Errorf("concurrent base.Fix = %q, want %q", got, "телефон привет")
				}
				if got := tenantA.Fix("макита телеыон"); got != "макита телефон" {
					t.Errorf("concurrent tenantA.Fix = %q, want %q", got, "макита телефон")
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		errCh <- tenantA.LoadTable("valid_words.tsv", []byte("сяоми\nрофлит\nвайб\n"))
	}()
	wg.Wait()
	if err := <-errCh; err != nil {
		t.Fatalf("concurrent tenantA.LoadTable failed: %v", err)
	}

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

func TestFrontCodedCorruptionNoPanic(t *testing.T) {
	base := NewWithUnigrams(map[string]uint32{"телефон": 1000, "привет": 1000}, nil)
	if got := base.Fix("телеыон"); got != "телефон" {
		t.Fatalf("precondition failed: %q", got)
	}

	malformed := map[string][]byte{
		"oversized_then_high_prefix": []byte("# front-coded-v1\n0" + strings.Repeat("а", 300) + "\n300б\n"),
		"missing_prefix_digit":       []byte("# front-coded-v1\nпривет\n"),
		"prefix_exceeds_prev":        []byte("# front-coded-v1\n0кот\n9а\n"),
		"prefix_decimal_overflow":    []byte("# front-coded-v1\n0кот\n9999999999999999999999а\n"),
		"invalid_utf8":               []byte("# front-coded-v1\n0\xff\xfe\xfd\n"),
		"empty_decoded_word":         []byte("# front-coded-v1\n0\n"),
		"truncated_gzip":             {0x1f, 0x8b, 0x08, 0x00, 0x00},
	}

	for name, payload := range malformed {
		fname := "valid_words.fc"
		if name == "truncated_gzip" {
			fname = "valid_words.fc.gz"
		}
		if _, err := LoadMemory(map[string][]byte{fname: payload}); err == nil {
			t.Errorf("LoadMemory(%s): expected error, got nil", name)
		}
		if _, err := LoadFS(NewMemoryFS(map[string][]byte{fname: payload})); err == nil {
			t.Errorf("LoadFS(%s): expected error, got nil", name)
		}
		if err := base.LoadTable(fname, payload); err == nil {
			t.Errorf("LoadTable(%s): expected error, got nil", name)
		}
		if got := base.Fix("телеыон"); got != "телефон" {
			t.Fatalf("LoadTable(%s) damaged existing Fix behavior: got %q", name, got)
		}
	}
}

func TestModelResourceBudgetsAndDoSGuards(t *testing.T) {
	// Tight resource limits must fail fast with ErrModelLimitExceeded
	orig := activeLoadLimits
	t.Cleanup(func() { activeLoadLimits = orig })

	activeLoadLimits = modelLoadLimits{
		maxManifestBytes:     256,
		maxCompressedBytes:   64,
		maxDecompressedBytes: 128,
		maxUnigramEntries:    3,
		maxValidWordEntries:  3,
		maxListEntries:       3,
		maxArenaBytes:        64,
		maxDeleteIndexBytes:  1024 * 1024,
	}

	if _, err := LoadMemory(map[string][]byte{"unigrams.tsv": []byte(strings.Repeat("а\t1\n", 30))}); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for oversized compressed payload, got %v", err)
	}

	// Zip-bomb: small compressed gzip that decompresses beyond 128 bytes
	var bomb bytes.Buffer
	gz := gzip.NewWriter(&bomb)
	_, _ = gz.Write([]byte(strings.Repeat("слово\t10\n", 40)))
	_ = gz.Close()
	if _, err := LoadMemory(map[string][]byte{"unigrams.tsv.gz": bomb.Bytes()}); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for decompressed gzip limit, got %v", err)
	}

	// Entry count limit
	activeLoadLimits.maxCompressedBytes = 4096
	activeLoadLimits.maxDecompressedBytes = 4096
	if _, err := LoadMemory(map[string][]byte{"unigrams.tsv": []byte("один\t1\nдва\t2\nтри\t3\nчетыре\t4\n")}); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for unigrams entry limit, got %v", err)
	}
	if _, err := LoadMemory(map[string][]byte{"valid_words.tsv": []byte("один\nдва\nтри\nчетыре\n")}); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for valid_words entry limit, got %v", err)
	}

	// Invalid frequencies in TSV must error rather than silently defaulting to 1
	activeLoadLimits = orig
	if _, err := LoadMemory(map[string][]byte{"unigrams.tsv": []byte("привет\tnotanumber\n")}); err == nil {
		t.Error("expected error for non-numeric frequency in unigrams.tsv")
	}
	if _, err := LoadMemory(map[string][]byte{"unigrams.tsv": []byte("привет\t0\n")}); err == nil {
		t.Error("expected error for zero frequency in unigrams.tsv")
	}

	// Derived SymSpell delete-index budget must stop oversized allocation cleanly
	activeLoadLimits = orig
	activeLoadLimits.maxDeleteIndexBytes = 128
	if _, err := LoadMemory(map[string][]byte{"unigrams.tsv": []byte("телефон\t100\nмонитор\t100\nпрограмма\t100\n")}); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for derived SymSpell delete-index budget, got %v", err)
	}
	activeLoadLimits = orig

	// Exact WeightedEditCost for 100-rune words with 1 trailing edit (must equal costGenericSub=1.2, NOT linear fallback!)
	long100A := strings.Repeat("а", 99) + "к"
	long100B := strings.Repeat("а", 99) + "м"
	if c := WeightedEditCost(long100A, long100B); c < costGenericSub-0.01 || c > costGenericSub+0.01 {
		t.Errorf("WeightedEditCost(100-rune 1-sub) = %v, want %v", c, costGenericSub)
	}
	// Oversized string (> 256 runes) vs empty string must match documented max(na,nb)*costGenericSub bound
	over257 := strings.Repeat("а", 257)
	wantBound := 257.0 * costGenericSub
	if c := WeightedEditCost(over257, ""); c < wantBound-0.01 || c > wantBound+0.01 {
		t.Errorf("WeightedEditCost(257, empty) = %v, want %v", c, wantBound)
	}
	// Oversized strings (> 256 runes) use O(1) bounded linear fallback without hanging
	hugeA := strings.Repeat("а", 2000)
	hugeB := strings.Repeat("б", 2000)
	if c := WeightedEditCost(hugeA, hugeB); c < 2000.0*costGenericSub-0.01 {
		t.Errorf("expected bounded linear cost for huge strings, got %v", c)
	}
	// Cumulative LoadMemory size cap rejects many medium files before copying
	activeLoadLimits = orig
	activeLoadLimits.maxCompressedBytes = 32
	if _, err := LoadMemory(map[string][]byte{
		"a.tsv": bytes.Repeat([]byte("a"), 30),
		"b.tsv": bytes.Repeat([]byte("b"), 30),
		"c.tsv": bytes.Repeat([]byte("c"), 30),
	}); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for cumulative LoadMemory size, got %v", err)
	}
	activeLoadLimits = orig
	eng := NewWithUnigrams(map[string]uint32{"телефон": 1000}, nil)
	if got := eng.Fix(hugeA); got != hugeA {
		t.Errorf("expected oversized token to remain unchanged")
	}
}

func TestStrictManifestImmutabilityAndAtomicVersionSwap(t *testing.T) {
	// Minimal manifest without tables/hashes/counts MUST fail
	if _, err := LoadMemory(map[string][]byte{"manifest.json": []byte(`{"schema_version":1}`)}); err == nil {
		t.Fatal("expected error for bare manifest.json without files/hashes/counts")
	}

	// Invalid SemVer forms in engine_min_version MUST fail
	for _, badVer := range []string{"-1.0.0", "+0.1.0", "01.0.0", "0.1.0-", "0.1.1+", "0.1.1-01", "99.9.9", "abc"} {
		badM, _ := json.Marshal(Manifest{
			SchemaVersion:    1,
			ModelVersion:     "2026.11.2",
			EngineMinVersion: badVer,
			Files:            map[string]string{"unigrams": "unigrams.tsv"},
			Counts:           map[string]int{"unigrams": 1},
			SHA256:           map[string]string{"unigrams.tsv": strings.Repeat("a", 64)},
		})
		if _, err := LoadMemory(map[string][]byte{
			"manifest.json": badM,
			"unigrams.tsv":  []byte("привет\t10\n"),
		}); err == nil {
			t.Errorf("expected error for engine_min_version=%q", badVer)
		}
	}
	// SemVer 2.0 numeric prerelease ordering: alpha.10 > alpha.2 and arbitrary-length numbers without overflow
	if ok, err := engineSatisfiesMinVersion("0.1.1-alpha.10", "0.1.1-alpha.2"); err != nil || !ok {
		t.Errorf("expected 0.1.1-alpha.10 >= 0.1.1-alpha.2, got ok=%v err=%v", ok, err)
	}
	if ok, err := engineSatisfiesMinVersion("0.1.1-alpha.2", "0.1.1-alpha.10"); err != nil || ok {
		t.Errorf("expected 0.1.1-alpha.2 < 0.1.1-alpha.10, got ok=%v err=%v", ok, err)
	}
	if ok, err := engineSatisfiesMinVersion("0.1.1-alpha.99999999999999999999999998", "0.1.1-alpha.99999999999999999999999999"); err != nil || ok {
		t.Errorf("expected huge numeric prerelease ...98 < ...99, got ok=%v err=%v", ok, err)
	}

	// Non-Cyrillic unigram rejected so Manifest().Counts never disagrees with Stats().Unigrams
	latinUni := []byte("abc\t1\n")
	latinSum := sha256.Sum256(latinUni)
	latinMan, _ := json.Marshal(Manifest{
		SchemaVersion:    1,
		ModelVersion:     "2026.11.2",
		EngineMinVersion: "0.1.0",
		Files:            map[string]string{"unigrams": "unigrams.tsv"},
		Counts:           map[string]int{"unigrams": 1},
		SHA256:           map[string]string{"unigrams.tsv": hex.EncodeToString(latinSum[:])},
	})
	if _, err := LoadMemory(map[string][]byte{"manifest.json": latinMan, "unigrams.tsv": latinUni}); err == nil {
		t.Fatal("expected count mismatch when non-indexable Latin unigram is filtered out")
	}

	// Duplicate valid_words entries must fail strict manifest count validation
	dupVal := []byte("макита\nмакита\n")
	dupSum := sha256.Sum256(dupVal)
	dupMan, _ := json.Marshal(Manifest{
		SchemaVersion:    1,
		ModelVersion:     "2026.11.2",
		EngineMinVersion: "0.1.0",
		Files:            map[string]string{"valid_words": "valid_words.tsv"},
		Counts:           map[string]int{"valid_words": 2},
		SHA256:           map[string]string{"valid_words.tsv": hex.EncodeToString(dupSum[:])},
	})
	if _, err := LoadMemory(map[string][]byte{"manifest.json": dupMan, "valid_words.tsv": dupVal}); err == nil {
		t.Fatal("expected count mismatch when valid_words contains duplicate forms")
	}

	makeBundle := func(modelVer, uniTSV, valTSV string) (map[string][]byte, []byte, []byte, []byte) {
		uBytes := []byte(uniTSV)
		vBytes := []byte(valTSV)
		uSum := sha256.Sum256(uBytes)
		vSum := sha256.Sum256(vBytes)
		uCnt := strings.Count(strings.TrimSpace(uniTSV), "\n") + 1
		vCnt := strings.Count(strings.TrimSpace(valTSV), "\n") + 1
		mBytes, _ := json.Marshal(Manifest{
			SchemaVersion:    1,
			ModelVersion:     modelVer,
			EngineMinVersion: "0.1.0",
			Files: map[string]string{
				"unigrams":    "unigrams.tsv",
				"valid_words": "valid_words.tsv",
			},
			Counts: map[string]int{
				"unigrams":    uCnt,
				"valid_words": vCnt,
			},
			SHA256: map[string]string{
				"unigrams.tsv":    hex.EncodeToString(uSum[:]),
				"valid_words.tsv": hex.EncodeToString(vSum[:]),
			},
		})
		return map[string][]byte{
			"manifest.json":   mBytes,
			"unigrams.tsv":    uBytes,
			"valid_words.tsv": vBytes,
		}, mBytes, uBytes, vBytes
	}

	filesA, _, _, _ := makeBundle("2026.11.1", "телефон\t5000\nпривет\t5000\n", "макита\n")
	_, mB, uB, vB := makeBundle("2026.11.2", "монитор\t8000\nтелефон\t5000\nпривет\t5000\n", "макита\nвайб\n")

	eng, err := LoadMemory(filesA)
	if err != nil {
		t.Fatalf("LoadMemory(A) failed: %v", err)
	}
	clone := eng.WithWhitelist("сяоми")

	// Manifest() must return an isolated deep copy (mutations must not leak into Engine or clones)
	mCopy := eng.Manifest()
	mCopy.ModelVersion = "HACKED"
	mCopy.Files["unigrams"] = "evil.tsv"
	mCopy.SHA256["unigrams.tsv"] = "0"
	if got := clone.Stats().ModelVersion; got != "2026.11.1" {
		t.Fatalf("Manifest() mutation leaked to clone: got %q", got)
	}
	if got := eng.Manifest().Files["unigrams"]; got != "unigrams.tsv" {
		t.Fatalf("Manifest().Files mutation leaked to engine: got %q", got)
	}

	// Stage manifest B and fail loading its table -> live snapshot MUST stay on version A!
	if err := eng.LoadTable("manifest.json", mB); err != nil {
		t.Fatalf("stage manifest B failed: %v", err)
	}
	if err := eng.LoadTable("unigrams.tsv", []byte("corrupt\t1\n")); err == nil {
		t.Fatal("expected sha256 mismatch for bad table B")
	}
	if st := eng.Stats(); st.ModelVersion != "2026.11.1" || st.Unigrams != 2 {
		t.Fatalf("failed staged load leaked manifest B: %+v", st)
	}

	// Now complete atomic swap A -> B under concurrent readers verifying consistent snapshots
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					st := clone.Stats()
					if (st.ModelVersion == "2026.11.1" && st.Unigrams != 2) ||
						(st.ModelVersion == "2026.11.2" && st.Unigrams != 3) {
						t.Errorf("torn (model, manifest) snapshot observed: %+v", st)
					}
					got := clone.Fix("манитор телеыон")
					if got != "манитор телефон" && got != "монитор телефон" {
						t.Errorf("unexpected concurrent Fix result: %q", got)
					}
				}
			}
		}()
	}

	if err := eng.LoadTable("unigrams.tsv", uB); err != nil {
		t.Fatalf("LoadTable(uB) failed: %v", err)
	}
	// Still waiting for valid_words B -> live snapshot must remain A!
	if st := eng.Stats(); st.ModelVersion != "2026.11.1" {
		t.Fatalf("premature manifest B publish before valid_words: %+v", st)
	}
	if err := eng.LoadTable("valid_words.tsv", vB); err != nil {
		t.Fatalf("LoadTable(vB) failed: %v", err)
	}
	close(stop)
	wg.Wait()

	if st := clone.Stats(); st.ModelVersion != "2026.11.2" || st.Unigrams != 3 || st.ValidWords != 5 {
		t.Fatalf("atomic swap A->B incomplete: %+v", st)
	}
	if got := clone.Fix("манитор телеыон"); got != "монитор телефон" {
		t.Fatalf("post-swap Fix failed: got %q", got)
	}
}

func TestCombiningMarksAndCoordinatesZeroHarm(t *testing.T) {
	eng := NewWithUnigrams(map[string]uint32{
		"привет": 50000, "привел": 40000, "телефон": 80000, "елка": 20000, "лак": 15000,
	}, nil)

	cases := []struct {
		in   string
		want string
	}{
		{"приве\u0301т", "приве\u0301т"},
		{"Е\u0308лка", "Е\u0308лка"},
		{"приве\u0301т, телеыон и Е\u0308лка!", "приве\u0301т, телефон и Е\u0308лка!"},
		{"и\u0306огурт", "и\u0306огурт"},
	}
	for _, tc := range cases {
		res := eng.Check(tc.in)
		if res.Corrected != tc.want {
			t.Errorf("Check(%q) = %q, want %q", tc.in, res.Corrected, tc.want)
		}
		// Verify byte coordinates for any emitted correction slice cleanly back to original word
		for _, c := range res.Corrections {
			if tc.in[c.ByteStart:c.ByteEnd] != c.Word {
				t.Errorf("Check(%q) bad byte span [%d:%d]=%q != %q", tc.in, c.ByteStart, c.ByteEnd, tc.in[c.ByteStart:c.ByteEnd], c.Word)
			}
		}
	}
}

func TestSymSpellSaturatedPrefixBucketRetention(t *testing.T) {
	// Saturate exact 7-rune prefix "электро" beyond symSpellMaxPrefixBucket (128)
	// and verify the highest-frequency target word is deterministically retained.
	uni := make(map[string]uint32, 160)
	for i := 0; i < 150; i++ {
		// Distinct Cyrillic suffixes
		a := rune('а' + (i / 26))
		b := rune('а' + (i % 26))
		uni[fmt.Sprintf("электро%c%c", a, b)] = uint32(10 + i)
	}
	uni["электросамокат"] = 5000
	eng := NewWithUnigrams(uni, nil)
	if got := eng.Fix("электросамакат"); got != "электросамокат" {
		t.Fatalf("saturated prefix bucket dropped high-freq candidate: got %q", got)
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
