package ruspell

import (
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

func TestV030UTF16CoordinatesAndFileOverlaysAndBatches(t *testing.T) {
	eng := loadProductionModelOrFail(t)

	// 1. UTF-16 code-unit spans on emoji (surrogate pair) + newline + Cyrillic
	text := "🚀 Старт\nкупитьтелефон и в ме сте\nлампа 60 ват"
	res := eng.Check(text)
	want := "🚀 Старт\nкупить телефон и вместе\nлампа 60 ватт"
	if res.Corrected != want {
		t.Fatalf("Check(%q) = %q, want %q", text, res.Corrected, want)
	}
	u16 := utf16.Encode([]rune(text))
	for _, c := range res.Corrections {
		if c.UTF16Pos < 0 || c.UTF16Len <= 0 || c.UTF16Pos+c.UTF16Len > len(u16) {
			t.Fatalf("out-of-range UTF-16 span [%d:%d] for %+v", c.UTF16Pos, c.UTF16Pos+c.UTF16Len, c)
		}
		gotSub := string(utf16.Decode(u16[c.UTF16Pos : c.UTF16Pos+c.UTF16Len]))
		if gotSub != c.Word {
			t.Fatalf("UTF-16 slice mismatch: got %q, want %q (span [%d:%d])", gotSub, c.Word, c.UTF16Pos, c.UTF16Pos+c.UTF16Len)
		}
	}

	// 2. WithWhitelistFile (.gz) and WithOverridesFile (.tsv) share base arenas cleanly
	dir := t.TempDir()
	wlPath := filepath.Join(dir, "brands.tsv.gz")
	f, err := os.Create(wlPath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	_, _ = gw.Write([]byte("# brands\nмакита\nсяоми\n"))
	_ = gw.Close()
	_ = f.Close()

	ovPath := filepath.Join(dir, "overrides.tsv")
	if err := os.WriteFile(ovPath, []byte("# overrides\nушм\tболгарка\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	e1, err := eng.WithWhitelistFile(wlPath)
	if err != nil {
		t.Fatalf("WithWhitelistFile: %v", err)
	}
	e2, err := e1.WithOverridesFile(ovPath)
	if err != nil {
		t.Fatalf("WithOverridesFile: %v", err)
	}
	if got := e2.Fix("купить макита и ушм"); got != "купить макита и болгарка" {
		t.Fatalf("overlay fix = %q", got)
	}
	// Missing file returns error cleanly
	if _, err := eng.WithWhitelistFile(filepath.Join(dir, "missing.tsv")); err == nil {
		t.Fatal("expected error for missing whitelist file")
	}
	if _, err := eng.WithOverridesFile(filepath.Join(dir, "missing.tsv")); err == nil {
		t.Fatal("expected error for missing overrides file")
	}

	// 3. FixBatchWithOptions and FixLayoutBatch determinism
	inputs := make([]string, 300)
	for i := range inputs {
		if i%2 == 0 {
			inputs[i] = "ghbdtn, купитьтелефон и лампа 60 ват"
		} else {
			inputs[i] = "купить xiaomi bosch iphone"
		}
	}
	b1 := eng.FixBatchWithOptions(inputs, Options{Profile: ProfileSafe}, 1)
	b4 := eng.FixBatchWithOptions(inputs, Options{Profile: ProfileSafe}, 4)
	for i := range inputs {
		if b1[i] != b4[i] {
			t.Fatalf("FixBatchWithOptions mismatch at %d: %q != %q", i, b1[i], b4[i])
		}
	}
	if b1[0] != "привет, купить телефон и лампа 60 ватт" {
		t.Fatalf("unexpected FixBatchWithOptions[0] = %q", b1[0])
	}

	lb := eng.FixLayoutBatch([]string{"ghbdtn vbh", "руддщ цщкдв", "xiaomi"}, 2)
	if lb[0] != "привет мир" || lb[1] != "hello world" || lb[2] != "xiaomi" {
		t.Fatalf("unexpected FixLayoutBatch: %#v", lb)
	}

	// 4. CheckBatchWithOptions and deterministic Fingerprint() (for HTTP API & downstream caches)
	cb1 := eng.CheckBatchWithOptions(inputs[:120], Options{Profile: ProfileSafe}, 1)
	cb4 := eng.CheckBatchWithOptions(inputs[:120], Options{Profile: ProfileSafe}, 4)
	if len(cb1) != 120 || len(cb4) != 120 {
		t.Fatalf("unexpected CheckBatchWithOptions lengths: %d / %d", len(cb1), len(cb4))
	}
	for i := range cb1 {
		if cb1[i].Corrected != cb4[i].Corrected || cb1[i].Changed != cb4[i].Changed || len(cb1[i].Corrections) != len(cb4[i].Corrections) {
			t.Fatalf("CheckBatchWithOptions mismatch at %d", i)
		}
	}

	fpBase := eng.Fingerprint()
	fpBase2 := eng.Fingerprint()
	if len(fpBase) != 64 || fpBase != fpBase2 {
		t.Fatalf("invalid or non-deterministic Fingerprint(): %q vs %q", fpBase, fpBase2)
	}
	if fpOv := e2.Fingerprint(); fpOv == fpBase {
		t.Fatalf("Fingerprint() must change when whitelist/overrides overlays are added")
	}
}

func TestV030FingerprintStandaloneCacheKey(t *testing.T) {
	base := New()

	// 1. Overrides delimiter-collision resistance (P1 #2)
	ov1 := base.WithOverrides(map[string]string{"слово": "один\nov:тест=два"})
	ov2 := base.WithOverrides(map[string]string{"слово": "один", "тест": "два"})
	if ov1.Fingerprint() == ov2.Fingerprint() {
		t.Fatalf("Fingerprint() collided on delimiter-bearing overrides: %s", ov1.Fingerprint())
	}

	// 2. All default Options fields affect Fingerprint()
	fpDefault := base.Fingerprint()
	fpMaxCandDefault := base.WithOptions(Options{MaxCandidates: 5}).Fingerprint()
	if fpDefault != fpMaxCandDefault {
		t.Fatalf("MaxCandidates=0 and MaxCandidates=5 should produce identical Fingerprint()")
	}
	variantOpts := []struct {
		name string
		opts Options
	}{
		{"ProfileBalanced", Options{Profile: ProfileBalanced}},
		{"DisableLayout", Options{DisableLayout: true}},
		{"DisableRUToENLayout", Options{DisableRUToENLayout: true}},
		{"DisableTypos", Options{DisableTypos: true}},
		{"DisableBigrams", Options{DisableBigrams: true}},
		{"DisableRealWordContext", Options{DisableRealWordContext: true}},
		{"DisableSegmentation", Options{DisableSegmentation: true}},
		{"DisableSplit", Options{DisableSplit: true}},
		{"DisableMerge", Options{DisableMerge: true}},
		{"DisableOverrides", Options{DisableOverrides: true}},
		{"CheckDigits", Options{CheckDigits: true}},
		{"CheckURLs", Options{CheckURLs: true}},
		{"CheckRomanNumerals", Options{CheckRomanNumerals: true}},
		{"IgnoreUppercase", Options{IgnoreUppercase: true}},
		{"IgnoreLatin", Options{IgnoreLatin: true}},
		{"IgnoreCapitalization", Options{IgnoreCapitalization: true}},
		{"FindRepeatWords", Options{FindRepeatWords: true}},
		{"ByWords", Options{ByWords: true}},
		{"MaxCandidates3", Options{MaxCandidates: 3}},
	}
	seen := map[string]string{fpDefault: "default"}
	for _, tc := range variantOpts {
		fp := base.WithOptions(tc.opts).Fingerprint()
		if prev, dup := seen[fp]; dup {
			t.Fatalf("Fingerprint() collision between %s and %s: %s", prev, tc.name, fp)
		}
		seen[fp] = tc.name
	}

	// 3. Manifest-less models of identical cardinality but different contents MUST differ
	mUniA, err := LoadMemory(map[string][]byte{"unigrams.tsv": []byte("молоко\t100\n")})
	if err != nil {
		t.Fatal(err)
	}
	mUniB, err := LoadMemory(map[string][]byte{"unigrams.tsv": []byte("яблоко\t100\n")})
	if err != nil {
		t.Fatal(err)
	}
	mUniC, err := LoadMemory(map[string][]byte{"unigrams.tsv": []byte("молоко\t500\n")})
	if err != nil {
		t.Fatal(err)
	}
	if mUniA.Fingerprint() == mUniB.Fingerprint() || mUniA.Fingerprint() == mUniC.Fingerprint() {
		t.Fatalf("Fingerprint() failed to distinguish same-size manifest-less unigram tables")
	}

	// Valid-word sets: same set in different row order -> same FP; different word of same size -> different FP
	mVal1, err := LoadMemory(map[string][]byte{"valid_words.tsv": []byte("альфа\nбета\n")})
	if err != nil {
		t.Fatal(err)
	}
	mVal2, err := LoadMemory(map[string][]byte{"valid_words.tsv": []byte("бета\nальфа\n")})
	if err != nil {
		t.Fatal(err)
	}
	mVal3, err := LoadMemory(map[string][]byte{"valid_words.tsv": []byte("альфа\nгамма\n")})
	if err != nil {
		t.Fatal(err)
	}
	if mVal1.Fingerprint() != mVal2.Fingerprint() {
		t.Fatalf("valid_words content digest should be order-independent")
	}
	if mVal1.Fingerprint() == mVal3.Fingerprint() {
		t.Fatalf("Fingerprint() collided on same-size different valid_words tables")
	}

	// Bigram tables: same pairs in different row order -> same FP; different freq or pair -> different FP
	mBi1, err := LoadMemory(map[string][]byte{"bigrams.tsv": []byte("лампа\tватт\t100\nдрагоценный\tметалл\t200\n")})
	if err != nil {
		t.Fatal(err)
	}
	mBi2, err := LoadMemory(map[string][]byte{"bigrams.tsv": []byte("драгоценный\tметалл\t200\nлампа\tватт\t100\n")})
	if err != nil {
		t.Fatal(err)
	}
	mBi3, err := LoadMemory(map[string][]byte{"bigrams.tsv": []byte("лампа\tватт\t100\nдрагоценный\tметалл\t999\n")})
	if err != nil {
		t.Fatal(err)
	}
	if mBi1.Fingerprint() != mBi2.Fingerprint() {
		t.Fatalf("bigrams content digest should be order-independent")
	}
	if mBi1.Fingerprint() == mBi3.Fingerprint() {
		t.Fatalf("Fingerprint() collided on same-size different bigram tables")
	}

	// Incremental LoadTable overlay on top of existing engine MUST change Fingerprint()
	fpBeforeBi := mUniA.Fingerprint()
	if err := mUniA.LoadTable("bigrams.tsv", []byte("молоко\tсвежее\t100\n")); err != nil {
		t.Fatal(err)
	}
	if mUniA.Fingerprint() == fpBeforeBi {
		t.Fatalf("LoadTable bigram overlay did not change Fingerprint()")
	}

	// SemVer 2.0.0 parity on >32-bit core integers and 5000-digit numeric prereleases
	if ok, err := engineSatisfiesMinVersion("2147483648.0.0", "2147483647.9.9"); err != nil || !ok {
		t.Fatalf("expected 2147483648.0.0 >= 2147483647.9.9, got ok=%v err=%v", ok, err)
	}
	hugeA := "0.3.0-" + string(make([]byte, 0)) + "99999999999999999999999998"
	hugeB := "0.3.0-99999999999999999999999999"
	if ok, err := engineSatisfiesMinVersion(hugeA, hugeB); err != nil || ok {
		t.Fatalf("expected %s < %s, got ok=%v err=%v", hugeA, hugeB, ok, err)
	}
}
