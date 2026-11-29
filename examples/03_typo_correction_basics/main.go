package main

import (
	"encoding/json"
	"fmt"

	"github.com/DimaKorshikov/ruspeller"
)

func main() {
	eng := ruspell.NewWithUnigrams(map[string]uint32{
		"привет":         50000,
		"купить":         90000,
		"телефон":        80000,
		"программа":      60000,
		"синхрофазотрон": 5000,
	}, nil)

	res := eng.Check("Првиет, хочу купить телеыон и синхрафазатрон!")
	fmt.Println("Original: ", res.Original)
	fmt.Println("Corrected:", res.Corrected)

	raw, _ := json.MarshalIndent(res.Corrections, "", "  ")
	fmt.Println(string(raw))
}
