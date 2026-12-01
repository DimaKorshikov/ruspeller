package ruspell

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

var (
	prodModelOnce sync.Once
	prodModelEng  *Engine
	prodModelErr  error
	prodModelSkip bool
)

func loadProductionModelOrFail(t *testing.T) *Engine {
	t.Helper()
	prodModelOnce.Do(func() {
		if _, err := os.Stat("model/manifest.json"); err != nil {
			prodModelSkip = true
			return
		}
		prodModelEng, prodModelErr = Load("model")
	})
	if prodModelSkip {
		t.Skip("bundled model/ not present")
	}
	if prodModelErr != nil {
		t.Fatalf("Load(model) failed: %v", prodModelErr)
	}
	return prodModelEng
}

func TestGoldenDomainCleanZeroHarm(t *testing.T) {
	eng := loadProductionModelOrFail(t)
	raw, err := os.ReadFile(filepath.Join("tests", "golden", "golden_domain_clean.tsv"))
	if err != nil {
		t.Fatalf("read golden_domain_clean.tsv: %v", err)
	}
	checked := 0
	for lineNo, line := range strings.Split(string(raw), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		parts := strings.Split(s, "\t")
		if len(parts) < 3 {
			t.Fatalf("line %d: malformed TSV", lineNo+1)
		}
		inp, exp, cat := parts[0], parts[1], parts[2]
		got := eng.Fix(inp)
		if got != exp {
			t.Errorf("line %d [%s]: Fix(%q) = %q, want %q", lineNo+1, cat, inp, got, exp)
		}
		if got2 := eng.Fix(got); got2 != got {
			t.Errorf("line %d [%s]: not idempotent: Fix(Fix(%q)) = %q != %q", lineNo+1, cat, inp, got2, got)
		}
		checked++
	}
	if checked < 50 {
		t.Fatalf("expected >= 50 clean domain sentences, got %d", checked)
	}
}

func TestGoldenSplitMergeAndContext(t *testing.T) {
	eng := loadProductionModelOrFail(t)
	raw, err := os.ReadFile(filepath.Join("tests", "golden", "golden_split_merge.tsv"))
	if err != nil {
		t.Fatalf("read golden_split_merge.tsv: %v", err)
	}
	checked := 0
	for lineNo, line := range strings.Split(string(raw), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		parts := strings.Split(s, "\t")
		if len(parts) < 3 {
			t.Fatalf("line %d: malformed TSV", lineNo+1)
		}
		inp, exp, cat := parts[0], parts[1], parts[2]
		got := eng.Fix(inp)
		if got != exp {
			t.Errorf("line %d [%s]: Fix(%q) = %q, want %q", lineNo+1, cat, inp, got, exp)
		}
		if got2 := eng.Fix(got); got2 != got {
			t.Errorf("line %d [%s]: not idempotent: Fix(Fix(%q)) = %q != %q", lineNo+1, cat, inp, got2, got)
		}
		checked++
	}
	if checked < 45 {
		t.Fatalf("expected >= 45 split/merge/context cases, got %d", checked)
	}
}

func TestGoldenProfilesContrastive(t *testing.T) {
	eng := loadProductionModelOrFail(t)
	raw, err := os.ReadFile(filepath.Join("tests", "golden", "golden_profiles.tsv"))
	if err != nil {
		t.Fatalf("read golden_profiles.tsv: %v", err)
	}
	checked := 0
	diverged := 0
	for lineNo, line := range strings.Split(string(raw), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		parts := strings.Split(s, "\t")
		if len(parts) < 4 {
			t.Fatalf("line %d: malformed TSV (need 4 cols)", lineNo+1)
		}
		inp, expSafe, expBal, cat := parts[0], parts[1], parts[2], parts[3]
		gotSafe := eng.FixWithOptions(inp, Options{Profile: ProfileSafe})
		gotBal := eng.FixWithOptions(inp, Options{Profile: ProfileBalanced})
		if gotSafe != expSafe {
			t.Errorf("line %d [%s] SAFE: Fix(%q) = %q, want %q", lineNo+1, cat, inp, gotSafe, expSafe)
		}
		if gotBal != expBal {
			t.Errorf("line %d [%s] BALANCED: Fix(%q) = %q, want %q", lineNo+1, cat, inp, gotBal, expBal)
		}
		if gotSafe != gotBal {
			diverged++
		}
		checked++
	}
	if checked != 50 {
		t.Fatalf("expected exactly 50 contrastive profile pairs, got %d", checked)
	}
	if diverged < 25 {
		t.Fatalf("expected >= 25 genuine Safe!=Balanced divergences, got %d", diverged)
	}
}

func TestBigramModelCompatibilityAndLoadTable(t *testing.T) {
	sha := func(b []byte) string {
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	}

	// 1. Backward compatibility: v0.2.0 engine loading a v0.1.x model WITHOUT bigrams.tsv.gz
	uniBytes := []byte("показ\t500\nфотографии\t4000\nфотографий\t1000\nтелефон\t5000\nкупить\t5000\nватт\t100\n")
	valBytes := []byte("ват\nкопье\n")
	mOld := map[string]any{
		"schema_version":     1,
		"model_version":      "2026.11.2",
		"engine_min_version": "0.1.0",
		"files": map[string]string{
			"unigrams":    "unigrams.tsv",
			"valid_words": "valid_words.tsv",
		},
		"counts": map[string]int{
			"unigrams":    6,
			"valid_words": 2,
		},
		"sha256": map[string]string{
			"unigrams.tsv":    sha(uniBytes),
			"valid_words.tsv": sha(valBytes),
		},
	}
	mOldBytes, _ := json.Marshal(mOld)
	eng, err := LoadMemory(map[string][]byte{
		"manifest.json":   mOldBytes,
		"unigrams.tsv":    uniBytes,
		"valid_words.tsv": valBytes,
	})
	if err != nil {
		t.Fatalf("v0.2.0 must load v0.1.x model without bigrams, got error: %v", err)
	}
	if st := eng.Stats(); st.Unigrams != 6 || st.Bigrams != 0 {
		t.Fatalf("unexpected stats on v0.1.x model: %+v", st)
	}
	if got := eng.Fix("показ фотографи"); got != "показ фотографии" {
		t.Fatalf("without bigrams expected unigram top-1 'показ фотографии', got %q", got)
	}

	// 2. Forward compatibility policy: model requiring engine_min_version > current Version is rejected
	mFuture := map[string]any{
		"schema_version":     1,
		"model_version":      "2099.01.1",
		"engine_min_version": "99.0.0",
		"files":              map[string]string{"unigrams": "unigrams.tsv"},
		"counts":             map[string]int{"unigrams": 6},
		"sha256":             map[string]string{"unigrams.tsv": sha(uniBytes)},
	}
	mFutureBytes, _ := json.Marshal(mFuture)
	if _, err := LoadMemory(map[string][]byte{"manifest.json": mFutureBytes, "unigrams.tsv": uniBytes}); err == nil {
		t.Fatalf("expected error for engine_min_version=99.0.0 on engine %s", Version)
	}

	// 3. Overlay LoadTable("bigrams.tsv") preserves unigrams & valid_words across zero-copy clones
	clone := eng.WithWhitelist("брендтест")
	biBytes := []byte("<num>\tватт\t200\nпоказ\tфотографий\t500\n")
	if err := clone.LoadTable("bigrams.tsv", biBytes); err != nil {
		t.Fatalf("overlay LoadTable(bigrams.tsv) failed: %v", err)
	}
	if st := eng.Stats(); st.Unigrams != 6 || st.Bigrams != 2 || st.ValidWords != 8 {
		t.Fatalf("parent stats after bigram overlay = %+v, want unigrams=6 bigrams=2 valid=8", st)
	}
	if got := eng.Fix("показ фотографи"); got != "показ фотографий" {
		t.Fatalf("with bigram overlay expected 'показ фотографий', got %q", got)
	}
	if got := eng.Fix("лампа 60 ват"); got != "лампа 60 ватт" {
		t.Fatalf("with <num> bigram overlay expected 'лампа 60 ватт', got %q", got)
	}

	// Updating valid_words via LoadTable MUST preserve bigrams too!
	if err := eng.LoadTable("valid_words.tsv", valBytes); err != nil {
		t.Fatalf("reload valid_words failed: %v", err)
	}
	if st := eng.Stats(); st.Bigrams != 2 || st.Unigrams != 6 {
		t.Fatalf("reloading valid_words dropped bigrams/unigrams: %+v", st)
	}

	// 4. Staged atomic manifest LoadTable with 3 tables (unigrams + valid_words + bigrams)
	biV2 := []byte("<num>\tватт\t500\nкупить\tтелефон\t400\nпоказ\tфотографий\t800\n")
	mV2 := map[string]any{
		"schema_version":     1,
		"model_version":      "2026.11.9",
		"engine_min_version": "0.2.0",
		"files": map[string]string{
			"unigrams":    "unigrams.tsv",
			"valid_words": "valid_words.tsv",
			"bigrams":     "bigrams.tsv",
		},
		"counts": map[string]int{
			"unigrams":    6,
			"valid_words": 2,
			"bigrams":     3,
		},
		"sha256": map[string]string{
			"unigrams.tsv":    sha(uniBytes),
			"valid_words.tsv": sha(valBytes),
			"bigrams.tsv":     sha(biV2),
		},
	}
	mV2Bytes, _ := json.Marshal(mV2)
	if err := eng.LoadTable("manifest.json", mV2Bytes); err != nil {
		t.Fatalf("stage manifest v2: %v", err)
	}
	// Corrupt bigrams must fail and preserve previous snapshot
	if err := eng.LoadTable("bigrams.tsv", []byte("corrupt\tline\n")); err == nil {
		t.Fatalf("expected error on corrupt staged bigrams.tsv")
	}
	if eng.Manifest().ModelVersion != "2026.11.2" {
		t.Fatalf("corrupt staged table mutated active manifest: %+v", eng.Manifest())
	}
	if err := eng.LoadTable("unigrams.tsv", uniBytes); err != nil {
		t.Fatalf("stage unigrams: %v", err)
	}
	if err := eng.LoadTable("valid_words.tsv", valBytes); err != nil {
		t.Fatalf("stage valid_words: %v", err)
	}
	// Still uncommitted until bigrams arrives!
	if eng.Manifest().ModelVersion != "2026.11.2" {
		t.Fatalf("staged manifest committed early before bigrams")
	}
	if err := eng.LoadTable("bigrams.tsv", biV2); err != nil {
		t.Fatalf("stage bigrams: %v", err)
	}
	if eng.Manifest().ModelVersion != "2026.11.9" || eng.Stats().Bigrams != 3 {
		t.Fatalf("staged commit failed: manifest=%+v stats=%+v", eng.Manifest(), eng.Stats())
	}
}

func TestBigramParserValidationAndLimits(t *testing.T) {
	badInputs := []struct {
		name string
		data []byte
	}{
		{"invalid_utf8", []byte("привет\tмир\t10\n\xff\xfe\tмир\t5\n")},
		{"missing_col", []byte("привет\t10\n")},
		{"extra_col", []byte("привет\tмир\t10\textra\n")},
		{"trailing_empty_col", []byte("кот\tспит\t10\t\n")},
		{"zero_freq", []byte("привет\tмир\t0\n")},
		{"bad_freq", []byte("привет\tмир\tabc\n")},
		{"nul_byte", []byte("при\x00вет\tмир\t10\n")},
	}
	for _, tc := range badInputs {
		if _, _, _, err := parseBigramTable(tc.data, 100, defaultModelLoadLimits); err == nil {
			t.Errorf("case %s: expected error, got nil", tc.name)
		}
	}

	// Unsorted deduplication returns exact raw vs unique counts
	unsorted := []byte("мир\tпривет\t10\nпривет\tмир\t20\nмир\tпривет\t30\n")
	bt, rawCnt, uniqCnt, err := parseBigramTable(unsorted, 100, defaultModelLoadLimits)
	if err != nil {
		t.Fatalf("parse unsorted bigrams: %v", err)
	}
	if rawCnt != 3 || uniqCnt != 2 || bt.freq("мир", "привет") != 30 {
		t.Fatalf("unsorted dedup mismatch: raw=%d uniq=%d freq=%d", rawCnt, uniqCnt, bt.freq("мир", "привет"))
	}

	// Entry limit check
	smallLimits := defaultModelLoadLimits
	smallLimits.maxBigramEntries = 2
	if _, _, _, err := parseBigramTable(unsorted, 2, smallLimits); !errors.Is(err, ErrModelLimitExceeded) {
		t.Fatalf("expected ErrModelLimitExceeded on bigram count limit, got %v", err)
	}

	// >255 distinct frequencies fallback path (exact uint32 storage)
	var many strings.Builder
	for i := 1; i <= 300; i++ {
		fmt.Fprintf(&many, "слово%03d\tтест\t%d\n", i, i)
	}
	btMany, rMany, uMany, err := parseBigramTable([]byte(many.String()), 500, defaultModelLoadLimits)
	if err != nil || rMany != 300 || uMany != 300 {
		t.Fatalf("many-distinct-freqs parse failed: raw=%d uniq=%d err=%v", rMany, uMany, err)
	}
	if btMany.freq("слово299", "тест") != 299 || len(btMany.tiers) != 0 {
		t.Fatalf("expected exact uint32 fallback for >255 distinct freqs, got freq=%d tiers=%d",
			btMany.freq("слово299", "тест"), len(btMany.tiers))
	}
}

func TestBigramTableEmpiricalFPRAndZeroAlloc(t *testing.T) {
	eng := loadProductionModelOrFail(t)
	snap := eng.loadSnapshot()
	if snap == nil || snap.model == nil || snap.model.bigrams == nil {
		t.Fatal("bundled model has no bigrams loaded")
	}
	bt := snap.model.bigrams
	if bt.Len() < 100000 {
		t.Fatalf("expected >= 100k bigrams in production model, got %d", bt.Len())
	}

	// Measure empirical false-positive rate on 100,000 guaranteed-absent synthetic pairs
	const probes = 100000
	falsePos := 0
	for i := 0; i < probes; i++ {
		w1 := "absentleft" + strconv.Itoa(i)
		w2 := "absentright" + strconv.Itoa(i)
		if bt.freq(w1, w2) != 0 {
			falsePos++
		}
	}
	fpr := float64(falsePos) / float64(probes)
	if fpr > 1e-4 {
		t.Fatalf("empirical bigram hash FPR too high: %d/%d (%.6f)", falsePos, probes, fpr)
	}
	t.Logf("Empirical 48-bit bigram FPR on %d bigrams: %d/%d (%.8f)", bt.Len(), falsePos, probes, fpr)

	// Verify zero heap allocations per bigram lookup (skip under -race where instrumentation may differ)
	allocs := testing.AllocsPerRun(200, func() {
		_ = bt.freq("потому", "что")
		_ = bt.freq("<num>", "ватт")
		_ = bt.freq("несуществующая", "пара")
	})
	if allocs > 0 {
		t.Errorf("expected 0 heap allocs per bigram lookup, got %.1f", allocs)
	}
}

func TestSplitMergeCoordinatesAndIdempotence(t *testing.T) {
	eng := loadProductionModelOrFail(t)
	text := "🚀 Старт\nкупитьтелефон и в ме сте\nпозовите кого нибудь и 60 ват"
	res := eng.Check(text)
	want := "🚀 Старт\nкупить телефон и вместе\nпозовите кого-нибудь и 60 ватт"
	if res.Corrected != want {
		t.Fatalf("Check(%q) = %q, want %q", text, res.Corrected, want)
	}
	if !res.Changed {
		t.Fatal("expected Changed=true")
	}

	// Verify every correction span matches exact bytes and UTF-8 rune offsets in original text
	seenKinds := make(map[CorrectionKind]int)
	for _, c := range res.Corrections {
		seenKinds[c.Kind]++
		if c.ByteStart < 0 || c.ByteEnd > len(text) || c.ByteStart >= c.ByteEnd {
			t.Fatalf("invalid byte span [%d:%d] for %+v", c.ByteStart, c.ByteEnd, c)
		}
		if text[c.ByteStart:c.ByteEnd] != c.Word {
			t.Errorf("byte span mismatch: text[%d:%d]=%q != c.Word=%q", c.ByteStart, c.ByteEnd, text[c.ByteStart:c.ByteEnd], c.Word)
		}
		wantPos := utf8.RuneCountInString(text[:c.ByteStart])
		wantLen := utf8.RuneCountInString(c.Word)
		if c.Pos != wantPos || c.Len != wantLen {
			t.Errorf("rune span mismatch for %q: got pos=%d len=%d, want pos=%d len=%d", c.Word, c.Pos, c.Len, wantPos, wantLen)
		}
	}
	if seenKinds[KindSplit] < 1 || seenKinds[KindMerge] < 2 || seenKinds[KindTypo] < 1 {
		t.Fatalf("expected split, merge, and typo kinds; got %+v", seenKinds)
	}

	// Idempotence check
	res2 := eng.Check(res.Corrected)
	if res2.Changed || res2.Corrected != res.Corrected {
		t.Fatalf("not idempotent: second pass changed %q -> %q", res.Corrected, res2.Corrected)
	}
}

func TestByWordsIgnoresNeighborContext(t *testing.T) {
	eng := loadProductionModelOrFail(t)
	// With ByWords=true, a token's correction must NOT depend on adjacent words
	// (neither bigram reranking nor trailing "и" split nor real-word numeric context).
	opts := Options{ByWords: true}
	isolated := eng.FixWithOptions("фотографи", opts)
	withLeft := eng.FixWithOptions("много фотографи", opts)
	if !strings.HasSuffix(withLeft, " "+isolated) {
		t.Fatalf("ByWords leaked left context: isolated=%q, withLeft=%q", isolated, withLeft)
	}
	if got := eng.FixWithOptions("лампа 60 ват", opts); got != "лампа 60 ват" {
		t.Fatalf("ByWords must not run real-word bigram disambiguation, got %q", got)
	}
	if got := eng.FixWithOptions("иностранныхи граждан", opts); got == "иностранных и граждан" {
		t.Fatalf("ByWords leaked right context into trailing 'и' split: %q", got)
	}
}

func TestProfileSafeBlocksUnilateralRealWordOverwrites(t *testing.T) {
	eng := loadProductionModelOrFail(t)
	cleanCases := []string{
		"В соре нашли старую монету",
		"Пустая сума для хлеба висела на крюке.",
		"Старик оставил суму около печи.",
		"Мы знали, что технологи придут завтра.",
		"Я понял, что либо ты, либо я ошибаюсь",
	}
	for _, s := range cleanCases {
		if got := eng.Fix(s); got != s {
			t.Fatalf("ProfileSafe corrupted clean phrase %q -> %q", s, got)
		}
	}
	// While numeric-unit and bilateral contexts still recover genuine typos:
	if got := eng.Fix("лампа 60 ват"); got != "лампа 60 ватт" {
		t.Fatalf("numeric unit real-word fix failed: %q", got)
	}
	if got := eng.Fix("драгоценный метал и камень"); got != "драгоценный металл и камень" {
		t.Fatalf("bilateral real-word fix failed: %q", got)
	}
}
