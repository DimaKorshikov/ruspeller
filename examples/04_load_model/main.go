package main

import (
	"fmt"
	"log"

	"github.com/DimaKorshikov/ruspeller"
)

func main() {
	// Загружаем версионированную 3-слойную модель с проверкой manifest.json и SHA-256
	base, err := ruspell.Load("model")
	if err != nil {
		log.Fatalf("load model: %v", err)
	}

	st := base.Stats()
	fmt.Printf("Model %s: unigrams=%d, valid_words=%d\n", st.ModelVersion, st.Unigrams, st.ValidWords)

	// Zero-copy overlay для доменного белого списка брендов и точечных замен
	shop := base.
		WithWhitelist("макита", "сяоми").
		WithOverrides(map[string]string{"ушм": "болгарка"})

	samples := []string{
		"ghbdtn, хочу купить телеыон и кросовки!",
		"Нужен аккамулятор и манитор для RTX-4070",
		"купить макита и ушм по цене 15000 руб",
		"вайбовые видосы про промпты и нейросети",
	}
	for _, s := range samples {
		fmt.Printf("%-48s -> %s\n", s, shop.Fix(s))
	}
}
