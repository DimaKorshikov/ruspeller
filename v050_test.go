package ruspell

import "testing"

// TestV050LexiconSyncAndInfraredTypo verifies the model 2026.12.6 additions in v0.5.0:
//  1. Everyday technical adjective paradigm "инфракрасный*" fixes the frequent typo
//     "инфрокрасный*" in both ProfileSafe and ProfileBalanced without hurting Zero-Harm.
//  2. rulemma v0.6.5 (dict=2026.12.7) modern Russian lexicon forms (+156 forms) are valid
//     (InVocab == true) and preserved untouched in both ProfileSafe and ProfileBalanced.
func TestV050LexiconSyncAndInfraredTypo(t *testing.T) {
	eng, err := Load("model")
	if err != nil {
		t.Fatalf("Load(model): %v", err)
	}
	bal := eng.WithOptions(Options{Profile: ProfileBalanced})

	mustFix := []struct {
		name string
		in   string
		want string
	}{
		{"infrakrasny_masc", "инфрокрасный теплый пол", "инфракрасный теплый пол"},
		{"infrakrasny_femn", "инфрокрасная лампа", "инфракрасная лампа"},
		{"infrakrasny_neut", "инфрокрасное излучение", "инфракрасное излучение"},
		{"infrakrasny_plur", "инфрокрасные обогреватели", "инфракрасные обогреватели"},
		{"infrakrasny_gent", "датчик инфрокрасного излучения", "датчик инфракрасного излучения"},
		{"infrakrasny_femn_gen", "нагрев инфрокрасной пленки", "нагрев инфракрасной пленки"},
		{"infrakrasny_plur_gen", "мощность инфрокрасных панелей", "мощность инфракрасных панелей"},
		{"infrakrasny_inst", "прогрев инфрокрасным светом", "прогрев инфракрасным светом"},
		{"infrakrasny_plur_inst", "обогрев инфрокрасными лучами", "обогрев инфракрасными лучами"},
		{"infrakrasny_prep", "в инфрокрасном диапазоне", "в инфракрасном диапазоне"},
		{"infrakrasny_femn_acc", "выбрать инфрокрасную сауну", "выбрать инфракрасную сауну"},
		{"infrakrasny_datv", "к инфрокрасному датчику", "к инфракрасному датчику"},
		{"infrakrasny_upper", "ИНФРОКРАСНЫЙ ОБОГРЕВАТЕЛЬ", "ИНФРАКРАСНЫЙ ОБОГРЕВАТЕЛЬ"},
	}
	for _, tc := range mustFix {
		if got := eng.Fix(tc.in); got != tc.want {
			t.Errorf("Safe Fix[%s](%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
		if got := bal.Fix(tc.in); got != tc.want {
			t.Errorf("Balanced Fix[%s](%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}

	preserveBoth := []struct {
		name string
		in   string
	}{
		{"termoventilyator", "купить термовентилятор и аэрогрильницу"},
		{"antiprobuksovochnaya", "антипробуксовочная и противобуксовочная система"},
		{"lyzherollery_espadrilii", "лыжероллеры и эспадрильи"},
		{"bumagounichtozhitel", "бумагоуничтожитель для офиса"},
		{"murom_city", "поездка в муром"},
		{"krakelyur_galvanika", "кракелюр и гальваника"},
		{"velosidene_oshipovka", "велосиденье и ошиповка"},
		{"audiobar_vidyakha", "аудиобар и новая видяха"},
		{"musoroszhigatelny", "мусоросжигательный завод"},
	}
	for _, tc := range preserveBoth {
		if got := eng.Fix(tc.in); got != tc.in {
			t.Errorf("Safe Fix[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
		if res := eng.Check(tc.in); res.Changed {
			t.Errorf("Safe Check[%s](%q).Changed = true (corrected=%q), want false", tc.name, tc.in, res.Corrected)
		}
		if got := bal.Fix(tc.in); got != tc.in {
			t.Errorf("Balanced Fix[%s](%q) = %q, want unchanged", tc.name, tc.in, got)
		}
		if res := bal.Check(tc.in); res.Changed {
			t.Errorf("Balanced Check[%s](%q).Changed = true (corrected=%q), want false", tc.name, tc.in, res.Corrected)
		}
	}

	wantInVocab := []string{
		"инфракрасный", "инфракрасная", "инфракрасное", "инфракрасные",
		"инфракрасного", "инфракрасной", "инфракрасных", "инфракрасным",
		"инфракрасными", "инфракрасном", "инфракрасную", "инфракрасному",
		"антипробуксовочная", "аудиобар", "аэрогрильница", "бумагоуничтожитель",
		"велосиденье", "видяха", "гальваника", "кракелюр", "лыжероллеры",
		"муром", "мусоросжигательный", "ошиповка", "противобуксовочная",
		"термовентилятор", "эспадрилья",
	}
	for _, w := range wantInVocab {
		if !eng.InVocab(w) {
			t.Errorf("InVocab(%q) = false, want true in model 2026.12.6", w)
		}
	}

	if eng.InVocab("инфрокрасный") {
		t.Errorf("InVocab(инфрокрасный) = true, want false (MUST_NOT_BE_VALID)")
	}
}
