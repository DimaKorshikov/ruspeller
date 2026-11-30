// Example 05: Contextual bigrams, 1->2 / 2->1 segmentation, and Safe vs Balanced profiles.
package main

import (
	"encoding/json"
	"fmt"
	"log"

	"github.com/DimaKorshikov/ruspeller"
)

func main() {
	eng, err := ruspell.Load("model")
	if err != nil {
		log.Fatalf("load model: %v", err)
	}
	st := eng.Stats()
	fmt.Printf("Model %s loaded: %d unigrams, %d valid forms, %d bigrams\n",
		st.ModelVersion, st.Unigrams, st.ValidWords, st.Bigrams)

	// 1. 1->2 splits, dictionary-verified hyphens, 2->1 / 3->1 merges, and contextual bigrams
	samples := []string{
		"купитьтелефон и вообщем незнаю",
		"ктото позвонил изза дождя",
		"в ме сте по тому что кого нибудь нет",
		"лампа 60 ват и купить вату",
		"драгоценный метал и камень, но он метал копье",
		"много фотографи и 10 фотографи",
	}
	for _, s := range samples {
		fmt.Printf("Safe: %s\n  -> %s\n", s, eng.Fix(s))
	}

	// 2. Contrastive ProfileSafe vs ProfileBalanced
	contrast := "Кто заменит Деппа в МГИМО, никада не поздно"
	safeOut := eng.FixWithOptions(contrast, ruspell.Options{Profile: ruspell.ProfileSafe})
	balOut := eng.FixWithOptions(contrast, ruspell.Options{Profile: ruspell.ProfileBalanced})
	fmt.Printf("Contrast Safe    : %s\n", safeOut)
	fmt.Printf("Contrast Balanced: %s\n", balOut)

	// 3. Structured Check JSON with split & merge kinds
	res := eng.Check("купитьтелефон и в ме сте")
	raw, _ := json.Marshal(res.Corrections)
	fmt.Printf("Corrections JSON : %s\n", string(raw))
}
