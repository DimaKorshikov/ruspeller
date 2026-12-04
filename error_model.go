package ruspell

import (
	"math"
	"unicode/utf8"
)

// Weighted edit costs for the Russian Noisy Channel error model P(typo | w).
const (
	costExact               = 0.0
	costYoFold              = 0.15 // е <-> ё
	costDoubleLetter        = 0.50 // нн <-> н, лл <-> л, сс <-> с ("програма", "караввай")
	costPleophonicVowel     = 0.48 // omitted echo vowel in Russian pleophony о[л/р]о, е[л/р]е ("проволка" -> "проволока", "хоршо" -> "хорошо")
	costSibilantPluralEnd   = 0.45 // final -ша/-жа/-ча/-ща -> -ши/-жи/-чи/-щи pluralia tantum back-formation ("беруша"/"бируша" -> "беруши")
	costSoftHardSign        = 0.55 // omitted/extra ь or ъ ("молодеж" -> "молодежь", "обявление")
	costTransposition       = 0.55 // adjacent swap ("првиет" <-> "привет")
	costPhoneticSub         = 0.55 // Russian phonetic/orthographic confusion (о/а, е/и, д/т, б/п, ...)
	costKeyboardSub         = 0.60 // adjacent ЙЦУКЕН key miss ("прмвет", "телеыон")
	costMidVowelSub         = 0.75 // secondary vowel confusion (о/е after sibilants: "хороше" -> "хорошо")
	costSkip1Metathesis     = 0.85 // non-adjacent 1-skip swap X Y Z <-> Z Y X in long words ("скороводка" -> "сковородка")
	costInsert              = 0.85 // omitted letter insertion ("телфон" -> "телефон", "велоспед" -> "велосипед")
	costDelete              = 0.95 // extra letter deletion inside word
	costFirstLetterDel      = 1.30 // deleting non-doubled first letter ("вобщем"->"общем", "всмысле"->"смысле")
	costTrailingNonDouble   = 1.15 // deleting non-doubled trailing letter ("еслиб"->"если", "проц"->"про")
	costGenericSub          = 1.20 // distant unrelated letter substitution
	costFirstLetterBias     = 0.25 // extra caution when replacing the first rune with an unrelated letter
)

// jcukenRows defines the physical Russian ЙЦУКЕН keyboard layout (row, col)
// with slight horizontal stagger modeled via Euclidean distance <= 1.35.
var jcukenCoords = map[rune][2]float64{
	'ё': {0, -0.5},
	'й': {0, 0}, 'ц': {0, 1}, 'у': {0, 2}, 'к': {0, 3}, 'е': {0, 4}, 'н': {0, 5},
	'г': {0, 6}, 'ш': {0, 7}, 'щ': {0, 8}, 'з': {0, 9}, 'х': {0, 10}, 'ъ': {0, 11},

	'ф': {1, 0.25}, 'ы': {1, 1.25}, 'в': {1, 2.25}, 'а': {1, 3.25}, 'п': {1, 4.25}, 'р': {1, 5.25},
	'о': {1, 6.25}, 'л': {1, 7.25}, 'д': {1, 8.25}, 'ж': {1, 9.25}, 'э': {1, 10.25},

	'я': {2, 0.75}, 'ч': {2, 1.75}, 'с': {2, 2.75}, 'м': {2, 3.75}, 'и': {2, 4.75}, 'т': {2, 5.75},
	'ь': {2, 6.75}, 'б': {2, 7.75}, 'ю': {2, 8.75},
}

// isAdjacentJcuken reports whether two lowercase Cyrillic runes are neighboring keys on ЙЦУКЕН.
func isAdjacentJcuken(a, b rune) bool {
	ca, oka := jcukenCoords[a]
	cb, okb := jcukenCoords[b]
	if !oka || !okb {
		return false
	}
	dx := ca[1] - cb[1]
	dy := ca[0] - cb[0]
	return dx*dx+dy*dy <= 1.85 // covers horizontal, vertical, and immediate diagonal neighbors
}

// isRussianPhoneticPair reports frequent Russian vowel reduction, devoicing,
// sibilant, and orthographic confusion pairs.
func isRussianPhoneticPair(a, b rune) bool {
	if a > b {
		a, b = b, a
	}
	switch a {
	case 'а':
		return b == 'о' || b == 'я'
	case 'б':
		return b == 'п'
	case 'в':
		return b == 'ф'
	case 'г':
		return b == 'к' || b == 'х'
	case 'д':
		return b == 'т'
	case 'е':
		return b == 'и' || b == 'я' || b == 'ё' || b == 'э'
	case 'ж':
		return b == 'ш'
	case 'з':
		return b == 'с'
	case 'и':
		return b == 'й' || b == 'ы' || b == 'е'
	case 'с':
		return b == 'ц'
	case 'у':
		return b == 'ю'
	case 'ч':
		return b == 'щ'
	case 'ш':
		return b == 'щ'
	case 'ъ':
		return b == 'ь'
	}
	return false
}

func isRussianSibilant(r rune) bool {
	return r == 'ш' || r == 'ж' || r == 'ч' || r == 'щ'
}

func isRussianConsonant(r rune) bool {
	return isCyrillicLetter(r) && !isRussianVowel(r) && r != 'ь' && r != 'ъ'
}

// isSkip1Metathesis reports whether equal-length words ra and rb (len >= 8) differ strictly
// by swapping two distinct non-final runes separated by one matching rune (X Y Z <-> Z Y X,
// e.g. "скороводка" <-> "сковородка", "дифеците" <-> "дефиците", "субедного" <-> "судебного").
func isSkip1Metathesis(ra, rb []rune) bool {
	n := len(ra)
	if n != len(rb) || n < 8 {
		return false
	}
	d1, d2 := -1, -1
	for i := 0; i < n; i++ {
		if ra[i] != rb[i] {
			if d1 < 0 {
				d1 = i
			} else if d2 < 0 {
				d2 = i
			} else {
				return false
			}
		}
	}
	return d1 >= 0 && d2 == d1+2 && d2 < n-1 && ra[d1] == rb[d2] && ra[d2] == rb[d1]
}

// substitutionCost returns the weighted cost of replacing rune a with rune b.
func substitutionCost(a, b rune) float64 {
	if a == b {
		return costExact
	}
	if (a == 'е' && b == 'ё') || (a == 'ё' && b == 'е') {
		return costYoFold
	}
	phon := isRussianPhoneticPair(a, b)
	kbd := isAdjacentJcuken(a, b)
	if phon && kbd {
		return 0.45 // both phonetically similar and adjacent keys
	}
	if phon {
		return costPhoneticSub
	}
	if kbd {
		return costKeyboardSub
	}
	if (a == 'е' && b == 'о') || (a == 'о' && b == 'е') {
		return costMidVowelSub
	}
	return costGenericSub
}

// maxWeightedEditRunes caps exact DP matrix dimensions in WeightedEditCost so
// pathological caller inputs cannot trigger quadratic CPU/memory DoS.
const maxWeightedEditRunes = 256

// WeightedEditCost computes the exact Optimal String Alignment (restricted Damerau-Levenshtein)
// distance between lowercase Russian words a (observed typo) and b (candidate word),
// incorporating ЙЦУКЕН keyboard adjacency, Russian phonetic pairs, double-letter edits,
// and adjacent transpositions.
//
// For inputs up to 256 runes, the exact OSA cost is computed. If either input exceeds
// 256 runes (or 1024 UTF-8 bytes), WeightedEditCost returns a deterministic linear upper
// bound max(runeLen(a), runeLen(b)) * costGenericSub (1.2 per rune) in O(1) extra memory
// to guard against quadratic DoS.
func WeightedEditCost(a, b string) float64 {
	if a == b {
		return 0
	}
	// Fast DoS guard before rune slice allocation for oversized strings
	if len(a) > maxWeightedEditRunes*4 || len(b) > maxWeightedEditRunes*4 {
		na := utf8.RuneCountInString(a)
		nb := utf8.RuneCountInString(b)
		if na > nb {
			return float64(na) * costGenericSub
		}
		return float64(nb) * costGenericSub
	}
	ra := []rune(a)
	rb := []rune(b)
	na, nb := len(ra), len(rb)
	if na > maxWeightedEditRunes || nb > maxWeightedEditRunes {
		if na > nb {
			return float64(na) * costGenericSub
		}
		return float64(nb) * costGenericSub
	}
	if na == 0 {
		return float64(nb) * costInsert
	}
	if nb == 0 {
		return float64(na) * costDelete
	}

	// Fast stack-friendly DP buffer for typical word lengths (<= 32 runes)
	const maxStack = 33
	var prev2Buf, prevBuf, curBuf [maxStack]float64
	var prev2, prev, cur []float64
	if nb < maxStack {
		prev2 = prev2Buf[:nb+1]
		prev = prevBuf[:nb+1]
		cur = curBuf[:nb+1]
	} else {
		prev2 = make([]float64, nb+1)
		prev = make([]float64, nb+1)
		cur = make([]float64, nb+1)
	}

	for j := 0; j <= nb; j++ {
		if j == 0 {
			prev[0] = 0
		} else {
			c := costInsert
			if j >= 2 && rb[j-1] == rb[j-2] {
				c = costDoubleLetter
			} else if rb[j-1] == 'ь' || rb[j-1] == 'ъ' {
				c = costSoftHardSign
			}
			prev[j] = prev[j-1] + c
		}
	}

	for i := 1; i <= na; i++ {
		delInit := costDelete
		if i == 1 {
			if na >= 2 && ra[0] == ra[1] {
				delInit = costDoubleLetter
			} else {
				delInit = costFirstLetterDel
			}
		} else if i >= 2 && ra[i-1] == ra[i-2] {
			delInit = costDoubleLetter
		}
		cur[0] = prev[0] + delInit

		for j := 1; j <= nb; j++ {
			subC := substitutionCost(ra[i-1], rb[j-1])
			if i == na && j == nb && na == nb && na >= 6 &&
				ra[i-1] == 'а' && rb[j-1] == 'и' &&
				ra[i-2] == rb[j-2] && isRussianSibilant(ra[i-2]) {
				subC = costSibilantPluralEnd
			} else if i == 1 && j == 1 && subC >= costGenericSub {
				subC += costFirstLetterBias
			}

			delC := costDelete
			isDoubleDel := (i >= 2 && ra[i-1] == ra[i-2]) || (i < na && ra[i-1] == ra[i])
			if isDoubleDel {
				delC = costDoubleLetter
			} else if ra[i-1] == 'ь' || ra[i-1] == 'ъ' {
				delC = costSoftHardSign
			} else if i == 1 {
				delC = costFirstLetterDel
			} else if i == na && j == nb {
				delC = costTrailingNonDouble
			}

			insC := costInsert
			isDoubleIns := (j >= 2 && rb[j-1] == rb[j-2]) || (j < nb && rb[j-1] == rb[j])
			if isDoubleIns {
				insC = costDoubleLetter
			} else if rb[j-1] == 'ь' || rb[j-1] == 'ъ' || (rb[j-1] == 'й' && j >= 2 && rb[j-2] == 'и') {
				insC = costSoftHardSign
			} else if na >= 5 && j >= 3 && j < nb &&
				(rb[j-1] == 'о' || rb[j-1] == 'е') &&
				rb[j-3] == rb[j-1] &&
				(rb[j-2] == 'л' || rb[j-2] == 'р') &&
				isRussianConsonant(rb[j]) {
				insC = costPleophonicVowel
			}

			best := prev[j-1] + subC
			if v := prev[j] + delC; v < best {
				best = v
			}
			if v := cur[j-1] + insC; v < best {
				best = v
			}
			// Adjacent transposition (OSA Damerau-Levenshtein)
			if i >= 2 && j >= 2 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] && ra[i-1] != ra[i-2] {
				if v := prev2[j-2] + costTransposition; v < best {
					best = v
				}
			}
			cur[j] = best
		}
		prev2, prev, cur = prev, cur, prev2
	}

	res := math.Round(prev[nb]*1000) / 1000
	if res > costSkip1Metathesis && isSkip1Metathesis(ra, rb) {
		return costSkip1Metathesis
	}
	return res
}

// rawEditDistanceLE2 quickly checks if standard OSA Damerau-Levenshtein distance
// between rune slices ra and rb is <= maxD (1 or 2).
func rawEditDistanceLE(ra, rb []rune, maxD int) int {
	na, nb := len(ra), len(rb)
	diff := na - nb
	if diff < 0 {
		diff = -diff
	}
	if diff > maxD {
		return maxD + 1
	}
	if na == 0 {
		return nb
	}
	if nb == 0 {
		return na
	}

	const maxStack = 48
	var p2Buf, pBuf, cBuf [maxStack]int
	var prev2, prev, cur []int
	if nb < maxStack {
		prev2 = p2Buf[:nb+1]
		prev = pBuf[:nb+1]
		cur = cBuf[:nb+1]
	} else {
		prev2 = make([]int, nb+1)
		prev = make([]int, nb+1)
		cur = make([]int, nb+1)
	}

	for j := 0; j <= nb; j++ {
		prev[j] = j
	}
	for i := 1; i <= na; i++ {
		cur[0] = i
		rowMin := cur[0]
		for j := 1; j <= nb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			v := prev[j-1] + cost
			if d := prev[j] + 1; d < v {
				v = d
			}
			if ins := cur[j-1] + 1; ins < v {
				v = ins
			}
			if i >= 2 && j >= 2 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				if tr := prev2[j-2] + 1; tr < v {
					v = tr
				}
			}
			cur[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > maxD {
			return maxD + 1
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[nb]
}
