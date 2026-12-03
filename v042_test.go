package ruspell

import (
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func gzipBytesForTest(t *testing.T, payload string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write([]byte(payload)); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

// TestV042SafePrecisionGuardrails verifies that v0.4.2 ProfileSafe protects short Russian
// abbreviations, everyday/technical/culinary terms, and transliterated names without
// breaking genuine Russian typos (3..14 runes).
func TestV042SafePrecisionGuardrails(t *testing.T) {
	eng, err := Load("model")
	if err != nil {
		t.Fatalf("Load(model): %v", err)
	}

	// Valid terms, abbreviations, culinary words, and transliterated names MUST NOT be corrupted in ProfileSafe.
	preserveCases := []struct {
		name string
		in   string
	}{
		{"abbrev_mfu", "мфу"},
		{"abbrev_mfu_ctx", "выбрать цветное мфу домой"},
		{"abbrev_uzo", "узо"},
		{"abbrev_uzo_ctx", "подключение узо на 16а"},
		{"abbrev_pgu", "пгу"},
		{"abbrev_pgu_ctx", "ремкомплект пгу для грузовика"},
		{"abbrev_rib", "риб"},
		{"abbrev_rib_ctx", "надувная лодка риб 380"},
		{"abbrev_gan", "ган"},
		{"abbrev_gan_ctx", "компактная ган зарядка 65вт"},
		{"abbrev_bad_sg", "бад"},
		{"abbrev_bad_pl", "бады"},
		{"abbrev_bad_ctx", "витаминные бады для сна"},
		{"fishing_voblery", "воблеры"},
		{"fishing_voblery_ctx", "уловистые воблеры на щуку"},
		{"fishing_vib", "виб"},
		{"fishing_vib_ctx", "зимний виб на судака"},
		{"chem_helat", "хелат"},
		{"chem_helat_ctx", "магний хелат в капсулах"},
		{"tech_materinka", "материнка"},
		{"tech_materinka_ctx", "новая материнка сокет ам4"},
		{"everyday_gelevye", "гелевые"},
		{"everyday_gelevye_ctx", "синие гелевые ручки набор"},
		{"everyday_stiki", "стики"},
		{"everyday_stiki_ctx", "набор стики с мятой"},
		{"culinary_nori", "нори"},
		{"culinary_nori_ctx", "хрустящие листы нори"},
		{"culinary_kazy", "казы"},
		{"culinary_kazy_ctx", "домашняя колбаса казы"},
		{"fashion_krop", "кроп"},
		{"fashion_krop_ctx", "хлопковый кроп топ"},
		{"brand_kia", "киа"},
		{"brand_kia_ctx", "коврики для киа сид"},
		{"brand_logan", "логан"},
		{"brand_logan_ctx", "чехлы на сиденья логан"},
		{"brand_nutella", "нутелла"},
		{"brand_nutella_ctx", "ореховая паста нутелла"},
		{"brand_snikers", "сникерс"},
		{"brand_snikers_ctx", "шоколадный батончик сникерс"},
		{"brand_glo", "гло"},
		{"brand_glo_ctx", "устройство гло гипер"},
		{"brand_hiami", "хиами"},
		{"brand_hiami_ctx", "зарядное устройство хиами"},
		{"modern_rulemma_v060_extra_form", "это было кринжем"},
	}
	for _, tc := range preserveCases {
		t.Run("preserve_"+tc.name, func(t *testing.T) {
			if got := eng.Fix(tc.in); got != tc.in {
				t.Errorf("Safe Fix(%q) = %q, want unchanged %q", tc.in, got, tc.in)
			}
		})
	}

	// Genuine common everyday/technical words added to model 2026.12.2 MUST also stay protected in ProfileBalanced.
	bal := eng.WithOptions(Options{Profile: ProfileBalanced})
	balancedPreserve := []string{
		"мфу", "узо", "пгу", "риб", "ган", "бад", "бады",
		"воблеры", "виб", "хелат", "материнка", "гелевые", "стики",
		"нори", "казы", "кроп",
	}
	for _, w := range balancedPreserve {
		if got := bal.Fix(w); got != w {
			t.Errorf("Balanced Fix(%q) = %q, want unchanged %q", w, got, w)
		}
	}

	// Genuine Russian typos (including 3-char top function words, soft-sign omissions, non-phonotactic
	// inputs, and multi-edit long words) MUST still be corrected in ProfileSafe!
	typoCases := []struct {
		in   string
		want string
	}{
		{"фсе", "все"},
		{"ето", "это"},
		{"еше", "еще"},
		{"лиш", "лишь"},
		{"ьыл", "был"},
		{"пян", "пьян"},
		{"првиет", "привет"},
		{"могозин", "магазин"},
		{"манитор", "монитор"},
		{"кросовки", "кроссовки"},
		{"телфон", "телефон"},
		{"аккамулятор", "аккумулятор"},
		{"караввай", "каравай"},
		{"синхрафазатрон", "синхрофазотрон"},
	}
	for _, tc := range typoCases {
		if got := eng.Fix(tc.in); got != tc.want {
			t.Errorf("Safe Fix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestV042WithWhitelistBytesAndOverridesBytes tests in-memory plain + gzip layering,
// Fingerprint parity with WithWhitelist/WithOverrides/File, immutability of base Engine,
// strict UTF-8 / malformed gzip / combined-limit errors, nil receiver, and concurrency.
func TestV042WithWhitelistBytesAndOverridesBytes(t *testing.T) {
	eng, err := Load("model")
	if err != nil {
		t.Fatalf("Load(model): %v", err)
	}

	// 1. Nil receiver guard (file methods tested on existing valid temp files so open errors cannot mask nil check)
	tmpDir := t.TempDir()
	validWLPath := filepath.Join(tmpDir, "valid_wl.txt")
	if err := os.WriteFile(validWLPath, []byte("квазибренд\n"), 0o600); err != nil {
		t.Fatalf("write validWLPath: %v", err)
	}
	validOVPath := filepath.Join(tmpDir, "valid_ov.tsv")
	if err := os.WriteFile(validOVPath, []byte("квазитипо\tквазислово\n"), 0o600); err != nil {
		t.Fatalf("write validOVPath: %v", err)
	}
	var nilEng *Engine
	if _, err := nilEng.WithWhitelistBytes([]byte("квазибренд\n")); err == nil {
		t.Fatal("expected error on nil Engine WithWhitelistBytes")
	}
	if _, err := nilEng.WithOverridesBytes([]byte("квазитипо\tквазислово\n")); err == nil {
		t.Fatal("expected error on nil Engine WithOverridesBytes")
	}
	if _, err := nilEng.WithWhitelistFile(validWLPath); err == nil {
		t.Fatal("expected error on nil Engine WithWhitelistFile with existing file")
	}
	if _, err := nilEng.WithOverridesFile(validOVPath); err == nil {
		t.Fatal("expected error on nil Engine WithOverridesFile with existing file")
	}

	// 2. Empty/nil blobs preserve Fingerprint and do not fail
	emptyWL, err := eng.WithWhitelistBytes(nil, []byte{})
	if err != nil {
		t.Fatalf("WithWhitelistBytes(empty): %v", err)
	}
	if emptyWL.Fingerprint() != eng.Fingerprint() {
		t.Fatalf("empty WithWhitelistBytes changed Fingerprint: %s != %s", emptyWL.Fingerprint(), eng.Fingerprint())
	}
	emptyOV, err := eng.WithOverridesBytes(nil, []byte{})
	if err != nil {
		t.Fatalf("WithOverridesBytes(empty): %v", err)
	}
	if emptyOV.Fingerprint() != eng.Fingerprint() {
		t.Fatalf("empty WithOverridesBytes changed Fingerprint: %s != %s", emptyOV.Fingerprint(), eng.Fingerprint())
	}

	// 3. Plain + gzip multi-blob WithWhitelistBytes parity with WithWhitelist and WithWhitelistFile
	plainWL := []byte("# plain whitelist\nпрвиет\n\nквазибренд\tignored_col2\n")
	gzWL := gzipBytesForTest(t, "# gz whitelist\nманитор\n")
	wlBytes, err := eng.WithWhitelistBytes(plainWL, gzWL)
	if err != nil {
		t.Fatalf("WithWhitelistBytes: %v", err)
	}
	wlDirect := eng.WithWhitelist("првиет", "квазибренд", "манитор")
	wlFilePath := filepath.Join(tmpDir, "wl.txt.gz")
	if err := os.WriteFile(wlFilePath, gzipBytesForTest(t, "првиет\nквазибренд\nманитор\n"), 0o600); err != nil {
		t.Fatalf("write wlFile: %v", err)
	}
	wlFromFile, err := eng.WithWhitelistFile(wlFilePath)
	if err != nil {
		t.Fatalf("WithWhitelistFile: %v", err)
	}
	if wlBytes.Fingerprint() != wlDirect.Fingerprint() || wlBytes.Fingerprint() != wlFromFile.Fingerprint() {
		t.Fatalf("Fingerprint mismatch: bytes=%s direct=%s file=%s",
			wlBytes.Fingerprint(), wlDirect.Fingerprint(), wlFromFile.Fingerprint())
	}
	if wlBytes.Fingerprint() == eng.Fingerprint() {
		t.Fatal("expected Fingerprint to change after WithWhitelistBytes")
	}
	// Layered whitelist protects "првиет" and "манитор" while base Engine still corrects them
	if got := wlBytes.Fix("првиет манитор"); got != "првиет манитор" {
		t.Errorf("wlBytes.Fix = %q, want unchanged", got)
	}
	if got := eng.Fix("првиет манитор"); got != "привет монитор" {
		t.Errorf("base eng mutated! eng.Fix = %q, want %q", got, "привет монитор")
	}

	// 4. Plain + gzip multi-blob WithOverridesBytes ordering (later blob wins) + Fingerprint parity
	plainOV := []byte("# first overrides\nифон\tайфон\nквазиключ\tпервый\n")
	gzOV := gzipBytesForTest(t, "# second overrides (wins on квазиключ)\nквазиключ\tвторой\n")
	ovBytes, err := eng.WithOverridesBytes(plainOV, gzOV)
	if err != nil {
		t.Fatalf("WithOverridesBytes: %v", err)
	}
	ovDirect := eng.WithOverrides(map[string]string{
		"ифон":      "айфон",
		"квазиключ": "второй",
	})
	if ovBytes.Fingerprint() != ovDirect.Fingerprint() {
		t.Fatalf("Overrides Fingerprint mismatch: bytes=%s direct=%s", ovBytes.Fingerprint(), ovDirect.Fingerprint())
	}
	if got := ovBytes.Fix("ифон и квазиключ"); got != "айфон и второй" {
		t.Errorf("ovBytes.Fix = %q, want %q", got, "айфон и второй")
	}
	if got := eng.Fix("квазиключ"); got != "квазиключ" {
		t.Errorf("base eng mutated on overrides: got %q", got)
	}

	// 5. Strict validation errors: invalid UTF-8, corrupt gzip, missing TAB in overrides
	if _, err := eng.WithWhitelistBytes([]byte{0xff, 0xfe, 0xfd}); err == nil {
		t.Error("expected UTF-8 error for WithWhitelistBytes")
	}
	if _, err := eng.WithWhitelistBytes([]byte{0x1f, 0x8b, 0x00, 0x01}); err == nil {
		t.Error("expected gzip error for WithWhitelistBytes")
	}
	if _, err := eng.WithOverridesBytes([]byte{0xff, 0xfe, '\t', 'a'}); err == nil {
		t.Error("expected UTF-8 error for WithOverridesBytes")
	}
	if _, err := eng.WithOverridesBytes([]byte("no_tab_here\n")); err == nil {
		t.Error("expected missing TAB error for WithOverridesBytes")
	}

	// 6. Combined multi-blob limit enforcement: entries (split-invariant), compressed bytes, and decompressed bytes
	origLimits := activeLoadLimits
	t.Cleanup(func() { activeLoadLimits = origLimits })
	activeLoadLimits.maxListEntries = 3

	if _, err := eng.WithWhitelistBytes([]byte("альфа\nбета\n"), []byte("гамма\nдельта\n")); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for combined whitelist blobs, got %v", err)
	}
	if _, err := eng.WithWhitelistBytes([]byte("альфа\nбета\n"), []byte("гамма\n")); err != nil {
		t.Errorf("expected exact-limit combined whitelist blobs to succeed, got %v", err)
	}
	if _, err := eng.WithWhitelistBytes([]byte("альфа\nбета\nгамма\n"), []byte("# comment only\n\n")); err != nil {
		t.Errorf("expected comment-only blob after exact-limit whitelist to succeed, got %v", err)
	}
	if _, err := eng.WithOverridesBytes([]byte("а\tб\nв\tг\n"), []byte("д\tе\nж\tз\n")); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for combined overrides blobs, got %v", err)
	}
	// Duplicate override keys MUST be counted identically regardless of how TSV rows are split across blobs!
	if _, err := eng.WithOverridesBytes([]byte("а\t1\nа\t2\nб\t3\nв\t4\n")); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for 4 override rows (with duplicate key) in 1 blob, got %v", err)
	}
	if _, err := eng.WithOverridesBytes([]byte("а\t1\n"), []byte("а\t2\nб\t3\nв\t4\n")); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for 4 override rows (with duplicate key) across 2 blobs, got %v", err)
	}
	// 3 accepted rows with a duplicate key (last value wins) MUST succeed in both 1-blob and 2-blob forms!
	ovDupSingle, err := eng.WithOverridesBytes([]byte("а\tпервый\nа\tвторой\nб\tтретий\n"))
	if err != nil {
		t.Errorf("expected 3 accepted override rows in 1 blob to succeed, got %v", err)
	}
	ovDupSplit, err := eng.WithOverridesBytes([]byte("а\tпервый\n"), []byte("а\tвторой\nб\tтретий\n"))
	if err != nil {
		t.Errorf("expected 3 accepted override rows across 2 blobs to succeed, got %v", err)
	}
	if ovDupSingle != nil && ovDupSplit != nil && ovDupSingle.Fingerprint() != ovDupSplit.Fingerprint() {
		t.Errorf("split-invariance Fingerprint mismatch: single=%s split=%s", ovDupSingle.Fingerprint(), ovDupSplit.Fingerprint())
	}
	if _, err := eng.WithOverridesBytes([]byte("а\tб\nв\tг\n"), []byte("д\tе\n")); err != nil {
		t.Errorf("expected exact-limit combined overrides blobs to succeed, got %v", err)
	}
	if _, err := eng.WithOverridesBytes([]byte("а\tб\nв\tг\nд\tе\n"), []byte("# comment only\n")); err != nil {
		t.Errorf("expected comment-only blob after exact-limit overrides to succeed, got %v", err)
	}

	// 6a. Cumulative compressed & decompressed byte budgets across multiple blobs (plain & gzip, including comment-only)
	activeLoadLimits = origLimits
	activeLoadLimits.maxCompressedBytes = 30
	activeLoadLimits.maxDecompressedBytes = 1024
	c1 := []byte("# 1234567890123456789\n") // 22 bytes (<= 30 individually, 44 > 30 combined)
	if _, err := eng.WithWhitelistBytes(c1, c1); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for combined plain compressed whitelist budget, got %v", err)
	}
	if _, err := eng.WithOverridesBytes(c1, c1); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for combined plain compressed overrides budget, got %v", err)
	}

	activeLoadLimits = origLimits
	activeLoadLimits.maxCompressedBytes = 1024
	activeLoadLimits.maxDecompressedBytes = 40
	// Plain comment-only blobs: 25 bytes each (<= 40 individually, 50 > 40 combined, 0 entries!)
	pComment := []byte("# 1234567890123456789012\n") // 25 bytes
	if _, err := eng.WithWhitelistBytes(pComment, pComment); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for combined plain decompressed whitelist budget, got %v", err)
	}
	if _, err := eng.WithOverridesBytes(pComment, pComment); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for combined plain decompressed overrides budget, got %v", err)
	}
	// Gzip comment-only blobs: tiny compressed size, 30 bytes decompressed each (<= 40 individually, 60 > 40 combined)
	gzComment := gzipBytesForTest(t, "# aaaaaaaaaaaaaaaaaaaaaaaaaaa\n") // 30 bytes uncompressed
	if _, err := eng.WithWhitelistBytes(gzComment, gzComment); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for combined gzip decompressed whitelist budget, got %v", err)
	}
	if _, err := eng.WithOverridesBytes(gzComment, gzComment); !errors.Is(err, ErrModelLimitExceeded) {
		t.Errorf("expected ErrModelLimitExceeded for combined gzip decompressed overrides budget, got %v", err)
	}
	// Exact cumulative decompressed fit (20 + 20 == 40) succeeds
	gzFit := gzipBytesForTest(t, "# 12345678901234567\n") // 20 bytes uncompressed
	if _, err := eng.WithWhitelistBytes(gzFit, gzFit); err != nil {
		t.Errorf("expected exact cumulative gzip decompressed whitelist budget to succeed, got %v", err)
	}
	if _, err := eng.WithOverridesBytes(gzFit, gzFit); err != nil {
		t.Errorf("expected exact cumulative gzip decompressed overrides budget to succeed, got %v", err)
	}
	activeLoadLimits = origLimits

	// 6b. Additive layering onto existing WithWhitelist / WithOverrides preserves prior entries
	layeredWL, err := eng.WithWhitelist("првиет").WithWhitelistBytes([]byte("манитор\n"))
	if err != nil {
		t.Fatalf("additive WithWhitelistBytes: %v", err)
	}
	if got := layeredWL.Fix("првиет манитор"); got != "првиет манитор" {
		t.Errorf("additive layeredWL.Fix = %q, want unchanged", got)
	}
	layeredOV, err := eng.WithOverrides(map[string]string{"ифон": "айфон"}).WithOverridesBytes([]byte("квазиключ\tцель\n"))
	if err != nil {
		t.Fatalf("additive WithOverridesBytes: %v", err)
	}
	if got := layeredOV.Fix("ифон и квазиключ"); got != "айфон и цель" {
		t.Errorf("additive layeredOV.Fix = %q, want %q", got, "айфон и цель")
	}

	// 7. Concurrent zero-copy usage under -race
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if wlBytes.Fix("првиет") != "првиет" {
					t.Errorf("concurrent wlBytes mismatch")
				}
				if ovBytes.Fix("ифон") != "айфон" {
					t.Errorf("concurrent ovBytes mismatch")
				}
				if eng.Fix("првиет") != "привет" {
					t.Errorf("concurrent base eng mismatch")
				}
			}
		}()
	}
	wg.Wait()
}
