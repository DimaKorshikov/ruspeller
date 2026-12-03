package ruspell

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestV043ZeroHarmAndTPControl verifies P0 semantic false-positive protection,
// orthographic variant preservation, P1 negative Zero-Harm regression cases,
// and positive TP control in BOTH ProfileSafe and ProfileBalanced.
func TestV043ZeroHarmAndTPControl(t *testing.T) {
	eng, err := Load("model")
	if err != nil {
		t.Fatalf("Load(model): %v", err)
	}
	bal := eng.WithOptions(Options{Profile: ProfileBalanced})

	// P0 + P1 valid Russian words & phrases that MUST remain untouched in BOTH Safe and Balanced.
	preserveBoth := []struct {
		name string
		in   string
	}{
		// P0 semantic false-positive cluster
		{"fiting_gen_pl", "фитинговых"},
		{"fiting_nom_sg", "фитинговый"},
		{"fiting_nom_pl", "фитинговые"},
		{"fiting_ctx", "комплект фитинговых соединений"},
		{"zadvoit_inf", "задвоить"},
		{"zadvoit_imp_sg", "задвой"},
		{"zadvoit_imp_pl", "задвойте"},
		{"zadvoit_imp_ctx_yo", "не задвой платёж"},
		{"zadvoit_imp_ctx_ye", "не задвой платеж"},
		{"zadvoit_past", "задвоил"},
		{"zadvoit_refl", "задвоились"},
		{"zadvoit_short_m", "задвоен"},
		{"zadvoit_short_f", "задвоена"},
		{"zadvoit_short_n", "задвоено"},
		{"zadvoit_short_pl", "задвоены"},
		{"zadvoit_noun", "задвоение"},
		{"zadvoit_ctx", "не задвоить платеж в системе"},
		{"akcionny_sg", "акционный"},
		{"akcionny_fem", "акционная"},
		{"akcionny_pl", "акционные"},
		{"akcionny_gen_pl", "акционных"},
		{"akcionny_ctx", "акционный товар недели"},
		// P0 orthographic variant pair (ритейл/ритейлер alongside ретейлер)
		{"riteiler_pl", "ритейлеры"},
		{"riteiler_sg", "ритейлер"},
		{"riteiler_gen_pl", "ритейлеров"},
		{"riteil_sg", "ритейл"},
		{"riteiler_ctx", "крупные ритейлеры рынка"},
		// P1 Zero-Harm negative regression cases (never -> реками / вине / слов / гнейса / рейса)
		{"reikami_single", "рейками"},
		{"reikami_ctx", "обшить стену рейками"},
		{"vize_single", "визе"},
		{"vize_ctx", "поездка по визе"},
		{"sloev_yo", "слоёв"},
		{"sloev_ye", "слоев"},
		{"sloev_ctx_yo", "несколько слоёв краски"},
		{"sloev_ctx_ye", "несколько слоев краски"},
		{"greisa_gen", "грейса"},
		{"greisa_nom", "грейс"},
		{"greisa_ctx", "льготный период грейса"},
		// rulemma v0.6.1 (2026.12.3) modern lexicon sync spot checks
		{"modern_v061_avtozapchasti", "автозапчасти"},
		{"modern_v061_adresnik", "адресник"},
		{"modern_v061_alkotester", "алкотестер"},
	}
	for _, tc := range preserveBoth {
		t.Run("safe_"+tc.name, func(t *testing.T) {
			if got := eng.Fix(tc.in); got != tc.in {
				t.Errorf("Safe Fix(%q) = %q, want unchanged %q", tc.in, got, tc.in)
			}
		})
		t.Run("balanced_"+tc.name, func(t *testing.T) {
			if got := bal.Fix(tc.in); got != tc.in {
				t.Errorf("Balanced Fix(%q) = %q, want unchanged %q", tc.in, got, tc.in)
			}
		})
	}

	// P0 TP control: genuine typos MUST still be repaired in BOTH Safe and Balanced.
	tpCases := []struct {
		in   string
		want string
	}{
		{"овочные", "овощные"},
		{"овочные консервы", "овощные консервы"},
		{"аккамулятор", "аккумулятор"},
	}
	for _, tc := range tpCases {
		if got := eng.Fix(tc.in); got != tc.want {
			t.Errorf("Safe Fix(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got := bal.Fix(tc.in); got != tc.want {
			t.Errorf("Balanced Fix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestV043InVocabAndCorrectionMetadata tests Engine.InVocab and Correction.InVocab
// across nil/layout-only/loaded/whitelisted engines, OOV typos, contextual real-word
// edits, splits, merges, overrides, and JSON serialization.
func TestV043InVocabAndCorrectionMetadata(t *testing.T) {
	// 1. Nil receiver and layout-only engine
	var nilEng *Engine
	if nilEng.InVocab("привет") {
		t.Error("nil Engine.InVocab must return false")
	}
	empty := New()
	if empty.InVocab("привет") || empty.InVocab("в") || empty.InVocab("") {
		t.Error("layout-only New().InVocab must return false without loaded model")
	}
	emptyWL := empty.WithWhitelist("КвазиБренд")
	if !emptyWL.InVocab("квазибренд") || !emptyWL.InVocab("КВАЗИБРЕНД") {
		t.Error("layout-only WithWhitelist must report whitelisted word in vocab")
	}

	// 2. Loaded model InVocab normalization & boundary cases
	eng, err := Load("model")
	if err != nil {
		t.Fatalf("Load(model): %v", err)
	}
	for _, w := range []string{
		"привет", "Привет", "слоёв", "слоев", "рейками", "визе", "грейса",
		"фитинговых", "задвоить", "задвой", "задвойте", "задвоен", "задвоена", "задвоено", "задвоены",
		"акционный", "ритейлеры", "кринжем",
		"в", "И", "кто\u2011то", "  овощные  ",
	} {
		if !eng.InVocab(w) {
			t.Errorf("InVocab(%q) = false, want true", w)
		}
	}
	for _, w := range []string{"", "   ", "овочные", "квазибренд", "привет мир", "a\x00b", "\x00привет", "привет\x00"} {
		if eng.InVocab(w) {
			t.Errorf("InVocab(%q) = true, want false", w)
		}
	}

	// Zero-copy whitelist overlay updates InVocab without mutating base Engine,
	// AND rejects multi-word / NUL-containing entries even if passed to WithWhitelist.
	wlEng := eng.WithWhitelist("квазибренд", "в ме сте", "привет мир", "a\x00b", "  онлайн\u2011бренд  ")
	if !wlEng.InVocab("КвазиБренд") {
		t.Error("whitelisted word not reported by wlEng.InVocab")
	}
	if !wlEng.InVocab("  онлайн\u2011бренд  ") || !wlEng.InVocab("онлайн-бренд") {
		t.Error("whitelisted hyphenated word with outer whitespace / U+2011 must report true")
	}
	for _, bad := range []string{"в ме сте", "привет мир", "a\x00b", "\x00квазибренд", "квазибренд\x00"} {
		if wlEng.InVocab(bad) {
			t.Errorf("wlEng.InVocab(%q) = true, want false for multi-word or NUL input", bad)
		}
	}
	if eng.InVocab("квазибренд") {
		t.Error("base engine mutated by WithWhitelist")
	}
	// Merge metadata MUST still report InVocab=false even if the spaced phrase was in WithWhitelist.
	resMergeWL := wlEng.Check("в ме сте")
	if resMergeWL.Corrected != "вместе" || len(resMergeWL.Corrections) != 1 ||
		resMergeWL.Corrections[0].Kind != KindMerge || resMergeWL.Corrections[0].InVocab {
		t.Errorf("unexpected merge correction with multi-word whitelist: %+v", resMergeWL)
	}

	// 3. Correction metadata: in_vocab / kind / confidence for OOV typo vs contextual real-word edit
	resOOV := eng.Check("овочные консервы")
	if !resOOV.Changed || resOOV.Corrected != "овощные консервы" || len(resOOV.Corrections) != 1 {
		t.Fatalf("unexpected OOV Check result: %+v", resOOV)
	}
	cOOV := resOOV.Corrections[0]
	if cOOV.Kind != KindTypo || cOOV.InVocab || cOOV.Confidence < 0.80 {
		t.Errorf("OOV correction metadata = {kind=%s in_vocab=%v conf=%.2f}, want kind=typo in_vocab=false conf>=0.80",
			cOOV.Kind, cOOV.InVocab, cOOV.Confidence)
	}

	// Contextual real-word edit ("лампа 60 ват" -> "лампа 60 ватт"): "ват" IS in vocab!
	resCtx := eng.Check("лампа 60 ват")
	if !resCtx.Changed || resCtx.Corrected != "лампа 60 ватт" || len(resCtx.Corrections) != 1 {
		t.Fatalf("unexpected contextual Check result: %+v", resCtx)
	}
	cCtx := resCtx.Corrections[0]
	if cCtx.Kind != KindTypo || !cCtx.InVocab || cCtx.Confidence < 0.70 {
		t.Errorf("contextual real-word correction metadata = {kind=%s in_vocab=%v conf=%.2f}, want kind=typo in_vocab=true",
			cCtx.Kind, cCtx.InVocab, cCtx.Confidence)
	}

	// Split & merge corrections have InVocab == false
	resSplit := eng.Check("купитьтелефон")
	if len(resSplit.Corrections) != 1 || resSplit.Corrections[0].Kind != KindSplit || resSplit.Corrections[0].InVocab {
		t.Errorf("unexpected split correction metadata: %+v", resSplit.Corrections)
	}
	resMerge := eng.Check("в ме сте")
	if len(resMerge.Corrections) != 1 || resMerge.Corrections[0].Kind != KindMerge || resMerge.Corrections[0].InVocab {
		t.Errorf("unexpected merge correction metadata: %+v", resMerge.Corrections)
	}

	// Overrides reflect whether source word was in vocab ("ушм" true, "ифон" false)
	ovEng := eng.WithOverrides(map[string]string{"ушм": "болгарка", "ифон": "айфон"})
	resOv := ovEng.Check("ушм и ифон")
	if len(resOv.Corrections) != 2 {
		t.Fatalf("expected 2 override corrections, got %+v", resOv.Corrections)
	}
	if resOv.Corrections[0].Word != "ушм" || !resOv.Corrections[0].InVocab || resOv.Corrections[0].Kind != KindOverride {
		t.Errorf("expected ушм override InVocab=true, got %+v", resOv.Corrections[0])
	}
	if resOv.Corrections[1].Word != "ифон" || resOv.Corrections[1].InVocab || resOv.Corrections[1].Kind != KindOverride {
		t.Errorf("expected ифон override InVocab=false, got %+v", resOv.Corrections[1])
	}

	// KindRepeat reflects whether the repeated source word itself is known (known -> true, OOV -> false)
	repOpts := Options{FindRepeatWords: true}
	resRepKnown := eng.CheckWithOptions("на на", repOpts)
	if len(resRepKnown.Corrections) != 1 || resRepKnown.Corrections[0].Kind != KindRepeat || !resRepKnown.Corrections[0].InVocab {
		t.Errorf("expected known KindRepeat InVocab=true, got %+v", resRepKnown.Corrections)
	}
	resRepOOV := eng.CheckWithOptions("квазибренд квазибренд", repOpts)
	if len(resRepOOV.Corrections) != 1 || resRepOOV.Corrections[0].Kind != KindRepeat || resRepOOV.Corrections[0].InVocab {
		t.Errorf("expected OOV KindRepeat InVocab=false, got %+v", resRepOOV.Corrections)
	}

	// 4. JSON serialization always includes explicit "in_vocab" boolean field (both false and true)
	rawOOV, err := json.Marshal(resOOV)
	if err != nil {
		t.Fatalf("marshal resOOV: %v", err)
	}
	if !strings.Contains(string(rawOOV), `"in_vocab":false`) {
		t.Errorf("expected explicit \"in_vocab\":false in JSON, got %s", string(rawOOV))
	}
	rawCtx, err := json.Marshal(resCtx)
	if err != nil {
		t.Fatalf("marshal resCtx: %v", err)
	}
	if !strings.Contains(string(rawCtx), `"in_vocab":true`) {
		t.Errorf("expected explicit \"in_vocab\":true in JSON, got %s", string(rawCtx))
	}
}
