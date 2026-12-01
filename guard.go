package ruspell

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// protectReason explains why Zero-Harm guardrails protected a token.
type protectReason uint8

const (
	protectNone protectReason = iota
	protectURL
	protectEmail
	protectTag
	protectDigits
	protectRomanNumeral
	protectUppercase
	protectShort
	protectMixedScript
	protectCombiningMark
	protectWhitelist
	protectValidWord
)

// isProtected evaluates Zero-Harm guardrails for a token before typo editing
// against a consistent immutable model snapshot.
// Note: pure Latin tokens are handled separately by layout detection before
// typo correction.
func (e *Engine) isProtected(tok token, opts Options, model *unigramModel) protectReason {
	s := tok.Text
	if s == "" {
		return protectShort
	}
	if !opts.CheckURLs {
		switch tok.Kind {
		case tokURL:
			return protectURL
		case tokEmail:
			return protectEmail
		case tokTag:
			return protectTag
		}
	}
	if tok.Kind == tokTag {
		return protectTag
	}

	// Preserve tokens containing Unicode combining marks (e.g. Russian stress '\u0301',
	// NFD 'Е\u0308лка', 'и\u0306огурт') intact rather than corrupting diacritics/coordinates.
	if hasCombiningMark(s) {
		return protectCombiningMark
	}

	// Digits, SKUs, numbers+units ("256гб", "12в", "RTX-4070", "авп17х4534", "8/256")
	if !opts.CheckDigits && hasDigit(s) {
		return protectDigits
	}

	// Technical tokens with slashes, pluses, or underscores ("б/у", "c++", "snake_case")
	if strings.ContainsAny(s, "/+_") {
		return protectDigits
	}

	// Roman numerals ("I", "II", "III", "IV", "XVII", "XXI", plus GOST "Iа", "IIб")
	if !opts.CheckRomanNumerals && isRomanNumeralToken(s) {
		return protectRomanNumeral
	}

	// Optional ALL-CAPS protection (acronyms like "ГОСТ", "МФУ", "НДС", "ООО", "ВПКЛЩЛЩВ")
	if opts.IgnoreUppercase && isAllUpperLetters(s) {
		return protectUppercase
	}

	// Mixed Cyrillic + Latin inside one token (codes/models/homoglyphs — do not blindly typo-edit)
	if hasCyrillic(s) && hasASCIIAlpha(s) {
		return protectMixedScript
	}

	// Whitelist check (normalized lowercase, ё -> е)
	norm := normalizeKey(s)
	if e != nil && len(e.whitelist) > 0 {
		if _, ok := e.whitelist[norm]; ok {
			return protectWhitelist
		}
	}

	// Known valid dictionary word: protected in both ProfileSafe and ProfileBalanced
	// (unigram-only v0.1 never replaces an already-valid dictionary word without context).
	if model != nil && model.isValid(norm) {
		return protectValidWord
	}

	// Very short tokens (< 3 runes) are protected from typo editing (high FP risk)
	if utf8.RuneCountInString(s) < 3 {
		return protectShort
	}

	return protectNone
}

func hasCombiningMark(s string) bool {
	for _, r := range s {
		if unicode.IsMark(r) {
			return true
		}
	}
	return false
}

func hasDigit(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			return true
		}
	}
	return false
}

func hasASCIIAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return false
}

// isAllUpperLetters returns true when s has >= 2 letters and all letters are uppercase.
func isAllUpperLetters(s string) bool {
	letters := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			if !unicode.IsUpper(r) {
				return false
			}
			letters++
		}
	}
	return letters >= 2
}

// isTitleCaseWord returns true when s starts with an uppercase letter and all remaining letters are lowercase.
func isTitleCaseWord(s string) bool {
	seen := 0
	for _, r := range s {
		if !unicode.IsLetter(r) {
			continue
		}
		if seen == 0 {
			if !unicode.IsUpper(r) {
				return false
			}
		} else if unicode.IsUpper(r) {
			return false
		}
		seen++
	}
	return seen >= 2
}

// hasMixedInternalCase returns true when a word contains both lowercase letters and an
// uppercase letter after the first letter (e.g. "опереЖУ", "МакБук", "iPhone").
func hasMixedInternalCase(s string) bool {
	hasLower := false
	hasLaterUpper := false
	seen := 0
	for _, r := range s {
		if !unicode.IsLetter(r) {
			continue
		}
		if unicode.IsLower(r) {
			hasLower = true
		} else if unicode.IsUpper(r) && seen > 0 {
			hasLaterUpper = true
		}
		seen++
	}
	return hasLower && hasLaterUpper
}

// isRomanNumeralToken detects valid uppercase Roman numerals I..MMMCMXCIX
// (and GOST suffixes like Iа, IIб, IIIв).
func isRomanNumeralToken(s string) bool {
	if s == "" || len(s) > 12 {
		return false
	}
	// Strip optional Cyrillic lowercase GOST suffix (а, б, в, г) after uppercase Roman
	trimmed := s
	if r, sz := utf8.DecodeLastRuneInString(s); r == 'а' || r == 'б' || r == 'в' || r == 'г' {
		trimmed = s[:len(s)-sz]
		if trimmed == "" {
			return false
		}
	}
	for i := 0; i < len(trimmed); i++ {
		switch trimmed[i] {
		case 'I', 'V', 'X', 'L', 'C', 'D', 'M':
		default:
			return false
		}
	}
	// Reject repeated invalid sequences like "IIII", "VV", "LL", "DD"
	if strings.Contains(trimmed, "IIII") || strings.Contains(trimmed, "XXXX") ||
		strings.Contains(trimmed, "CCCC") || strings.Contains(trimmed, "MMMM") ||
		strings.Contains(trimmed, "VV") || strings.Contains(trimmed, "LL") || strings.Contains(trimmed, "DD") {
		return false
	}
	return true
}

// normalizeKey lowercases s, folds ё/Ё -> е, and normalizes Unicode non-breaking hyphen (U+2011) -> '-'
// for dictionary and whitelist lookup.
func normalizeKey(s string) string {
	low := strings.ToLower(s)
	if strings.ContainsRune(low, 'ё') {
		low = strings.ReplaceAll(low, "ё", "е")
	}
	if strings.ContainsRune(low, '\u2011') {
		low = strings.ReplaceAll(low, "\u2011", "-")
	}
	return low
}

// preserveCase transfers capitalization pattern of orig onto repl:
// ALL CAPS -> ALL CAPS, Title Case -> Title Case, lowercase -> lowercase.
func preserveCase(orig, repl string) string {
	if orig == "" || repl == "" {
		return repl
	}
	allUpper := true
	letterCount := 0
	var firstLetter rune
	for _, r := range orig {
		if unicode.IsLetter(r) {
			if letterCount == 0 {
				firstLetter = r
			}
			letterCount++
			if !unicode.IsUpper(r) {
				allUpper = false
			}
		}
	}
	if letterCount == 0 {
		return repl
	}
	if allUpper && letterCount >= 2 {
		return strings.ToUpper(repl)
	}
	if unicode.IsUpper(firstLetter) {
		r, sz := utf8.DecodeRuneInString(repl)
		return string(unicode.ToUpper(r)) + repl[sz:]
	}
	return repl
}
