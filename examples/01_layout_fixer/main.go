package main

import (
	"fmt"

	"github.com/DimaKorshikov/ruspeller"
)

func main() {
	eng := ruspell.New()

	samples := []string{
		"ghbdtn vbh",
		"Ghbdtn, vbh!",
		"rfr ltkf?",
		"gj;fkeqcnf, [jhjij",
		"z gjitk d vfufpby",
		"regbnm iphone",
		"купить xiaomi bosch iphone",
		"купить apple macbook pro",
	}

	for _, s := range samples {
		fixed := eng.FixLayout(s)
		fmt.Printf("%-30s -> %s\n", s, fixed)
	}
}
