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
