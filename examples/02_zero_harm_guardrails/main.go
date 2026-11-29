package main

import (
	"fmt"

	"github.com/DimaKorshikov/ruspeller"
)

func main() {
	base := ruspell.NewWithUnigrams(map[string]uint32{
		"купить":  90000,
		"кабель":  40000,
		"макета":  10000,
		"поехал":  25000,
		"полетел": 20000,
		"кипр":    10000,
	}, nil)

	// Zero-copy tenant whitelist protects domain brand without copying model arenas
	shop := base.WithWhitelist("макита").WithOverrides(map[string]string{
		"ушм": "болгарка",
	})

	protectedSamples := []string{
		"купить макита и RTX-4070",
		"кабель 256гб 12в https://rulemma.ru/tools/",
		"XVII век ГОСТ Iа IIб",
		"купить ушм",
	}
	for _, s := range protectedSamples {
		fmt.Printf("%-44s -> %s\n", s, shop.Fix(s))
	}

	// Highlight consecutive duplicate words without silently breaking text
	res := shop.CheckWithOptions("я полетел на на Кипр", ruspell.Options{FindRepeatWords: true})
	fmt.Printf("repeat check: %d issue(s) -> %+v\n", len(res.Corrections), res.Corrections)
}
