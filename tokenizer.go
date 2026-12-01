package ruspell

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// tokenKind classifies a span emitted by the lossless tokenizer.
type tokenKind uint8

const (
	tokWord tokenKind = iota
	tokURL
	tokEmail
	tokTag // #hashtag or @mention
)

// token represents one word-like span with exact UTF-8 byte and rune coordinates.
type token struct {
	Text      string
	Kind      tokenKind
	ByteStart int
	ByteEnd   int
	RunePos   int
	Row       int
	Col       int
	RuneLen   int
}

// isQWERTYLayoutPunct reports characters that are punctuation in QWERTY
// but Russian letters in ЙЦУКЕН (ж, э, х, ъ, б, ю, ё).
func isQWERTYLayoutPunct(r rune) bool {
	switch r {
	case ';', ':', '\'', '"', '[', '{', ']', '}', ',', '<', '.', '>', '`', '~':
		return true
	}
	return false
}

// isWordCoreRune reports whether r is a letter, digit, or underscore.
func isWordCoreRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// isWordContinuationRune reports whether r continues an existing word token
// (including Unicode combining marks such as stress '\u0301' or NFD diaeresis '\u0308').
func isWordContinuationRune(r rune) bool {
	return isWordCoreRune(r) || unicode.IsMark(r)
}

// isURLToken detects http(s)://, ftp://, www., and domain-like tokens (example.com/path).
func isURLToken(s string) bool {
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "ftp://") || strings.HasPrefix(low, "www.") {
		return true
	}
	// Bare domain or filename with common TLD/extension (e.g. rulemma.ru, mascow.com, file.json)
	if strings.ContainsRune(low, '@') {
		return false
	}
	slashIdx := strings.IndexByte(low, '/')
	host := low
	if slashIdx >= 0 {
		host = low[:slashIdx]
	}
	dotIdx := strings.LastIndexByte(host, '.')
	if dotIdx <= 0 || dotIdx >= len(host)-1 {
		return false
	}
	// Must have ASCII alphanumeric host chars only (do not confuse with Russian layout like "k.,k.")
	for i := 0; i < len(host); i++ {
		c := host[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_') {
			return false
		}
	}
	tld := host[dotIdx+1:]
	if len(tld) < 2 || len(tld) > 6 {
		return false
	}
	_, isKnown := knownDomainOrFileExt[tld]
	return isKnown
}

var knownDomainOrFileExt = map[string]struct{}{
	// TLDs
	"ru": {}, "su": {}, "rf": {}, "com": {}, "net": {}, "org": {}, "io": {}, "dev": {},
	"ai": {}, "app": {}, "me": {}, "co": {}, "uk": {}, "de": {}, "fr": {}, "ua": {},
	"by": {}, "kz": {}, "info": {}, "biz": {}, "pro": {}, "shop": {}, "site": {},
	"online": {}, "store": {}, "tech": {}, "cloud": {}, "gov": {}, "edu": {}, "tv": {},
	// Common file extensions (IGNORE_URLS in Speller covers filenames too)
	"txt": {}, "md": {}, "json": {}, "yaml": {}, "yml": {}, "xml": {}, "csv": {}, "tsv": {},
	"html": {}, "htm": {}, "css": {}, "js": {}, "ts": {}, "tsx": {}, "jsx": {}, "go": {},
	"py": {}, "rs": {}, "php": {}, "java": {}, "kt": {}, "cs": {}, "cpp": {}, "hpp": {},
	"pdf": {}, "doc": {}, "docx": {}, "xls": {}, "xlsx": {}, "ppt": {}, "pptx": {},
	"png": {}, "jpg": {}, "jpeg": {}, "gif": {}, "svg": {}, "webp": {}, "mp4": {}, "mp3": {},
	"zip": {}, "tar": {}, "gz": {}, "rar": {}, "7z": {}, "exe": {}, "dll": {}, "so": {}, "wasm": {},
}

// isEmailToken detects user@domain.tld tokens.
func isEmailToken(s string) bool {
	at := strings.IndexByte(s, '@')
	if at <= 0 || at >= len(s)-3 {
		return false
	}
	if strings.IndexByte(s[at+1:], '@') >= 0 {
		return false
	}
	domain := s[at+1:]
	dot := strings.LastIndexByte(domain, '.')
	return dot > 0 && dot < len(domain)-1
}

// tokenize splits text into word-like tokens while keeping exact byte & rune
// coordinates. It preserves URLs, emails, hashtags/mentions, hyphenated codes,
// and internal QWERTY layout punctuation (e.g. "gj;fkeqcnf", "hf,jnf", "k.,k.").
func tokenize(text string) []token {
	var tokens []token
	n := len(text)
	bytePos := 0
	runePos := 0
	row := 0
	col := 0

	advance := func(targetByte int) {
		for bytePos < targetByte {
			r, sz := utf8.DecodeRuneInString(text[bytePos:])
			bytePos += sz
			runePos++
			if r == '\n' {
				row++
				col = 0
			} else {
				col++
			}
		}
	}

	i := 0
	for i < n {
		r, sz := utf8.DecodeRuneInString(text[i:])
		if unicode.IsSpace(r) {
			i += sz
			continue
		}
		// Find full non-whitespace chunk
		chunkStart := i
		for i < n {
			r2, sz2 := utf8.DecodeRuneInString(text[i:])
			if unicode.IsSpace(r2) {
				break
			}
			i += sz2
		}
		chunkEnd := i

		// Trim outer wrapping punctuation that is never part of URL/email/word
		tStart, tEnd := trimOuterSentencePunct(text, chunkStart, chunkEnd)
		if tStart >= tEnd {
			continue
		}
		chunk := text[tStart:tEnd]

		// 1. Check whole-chunk special classes (URL, email, #tag / @mention)
		if isEmailToken(chunk) {
			advance(tStart)
			tokens = append(tokens, makeToken(text, tStart, tEnd, runePos, row, col, tokEmail))
			continue
		}
		if isURLToken(chunk) {
			advance(tStart)
			tokens = append(tokens, makeToken(text, tStart, tEnd, runePos, row, col, tokURL))
			continue
		}
		if (chunk[0] == '#' || chunk[0] == '@') && len(chunk) > 1 {
			advance(tStart)
			tokens = append(tokens, makeToken(text, tStart, tEnd, runePos, row, col, tokTag))
			continue
		}

		// 2. If chunk looks like an ASCII+QWERTY-layout token (has ASCII letters and
		//    internal/boundary QWERTY layout punctuation like "hf,jnf", "[jhjij", "gj;fkeqcnf", "k.,k.")
		//    OR a mid-word mixed Cyrillic+ASCII layout switch with internal QWERTY punctuation strictly
		//    inside the ASCII segment (e.g. "обhf,jnrf" -> "обработка", while splitting "привет,world"),
		//    keep it intact so layout.go can inspect it cleanly!
		if isPotentialLayoutChunk(chunk) || isPotentialMixedLayoutChunk(chunk) {
			advance(tStart)
			tokens = append(tokens, makeToken(text, tStart, tEnd, runePos, row, col, tokWord))
			continue
		}

		// 3. Standard word extraction inside chunk (handles e.g. "привет,мир" or "(слово)" or "RTX-4070")
		j := chunkStart
		for j < chunkEnd {
			rj, szj := utf8.DecodeRuneInString(text[j:])
			if !isWordCoreRune(rj) {
				j += szj
				continue
			}
			wStart := j
			j += szj
			for j < chunkEnd {
				rk, szk := utf8.DecodeRuneInString(text[j:])
				if isWordContinuationRune(rk) {
					j += szk
					continue
				}
				// Allow internal hyphen (ASCII '-' or Unicode non-breaking hyphen U+2011),
				// slash (б/у, 8/256), dot/comma between digits (1.5, 2,6), apostrophe (O'Reilly)
				if (rk == '-' || rk == '\u2011' || rk == '/' || rk == '\'' || rk == '’') && j+szk < chunkEnd {
					nextR, _ := utf8.DecodeRuneInString(text[j+szk:])
					if isWordCoreRune(nextR) {
						j += szk
						continue
					}
				}
				if (rk == '.' || rk == ',') && j+szk < chunkEnd {
					prevR, _ := utf8.DecodeLastRuneInString(text[wStart:j])
					nextR, _ := utf8.DecodeRuneInString(text[j+szk:])
					if unicode.IsDigit(prevR) && unicode.IsDigit(nextR) {
						j += szk
						continue
					}
				}
				// Trailing '+' in tech tokens (C++, 18+, pro+, A+++)
				if rk == '+' {
					j += szk
					continue
				}
				break
			}
			advance(wStart)
			tokens = append(tokens, makeToken(text, wStart, j, runePos, row, col, tokWord))
		}
	}

	return tokens
}

func makeToken(text string, bStart, bEnd, rPos, row, col int, kind tokenKind) token {
	sub := text[bStart:bEnd]
	return token{
		Text:      sub,
		Kind:      kind,
		ByteStart: bStart,
		ByteEnd:   bEnd,
		RunePos:   rPos,
		Row:       row,
		Col:       col,
		RuneLen:   utf8.RuneCountInString(sub),
	}
}

// trimOuterSentencePunct strips brackets, quotes, and sentence-end markers that cannot
// belong to URLs, emails, or core words (while preserving leading/trailing QWERTY layout
// chars if the chunk is an ASCII layout candidate).
func trimOuterSentencePunct(text string, start, end int) (int, int) {
	for start < end {
		prevStart, prevEnd := start, end
		for start < end {
			r, sz := utf8.DecodeRuneInString(text[start:end])
			switch r {
			case '(', '«', '„', '“', '—', '–', '•':
				start += sz
			default:
				goto trimRight
			}
		}
	trimRight:
		for start < end {
			r, sz := utf8.DecodeLastRuneInString(text[start:end])
			switch r {
			case ')', '»', '“', '”', '!', '?', '…', '—', '–':
				end -= sz
			case '.', ',', ';', ':':
				// Keep trailing layout-punct if chunk contains ASCII letters (handled later in layout.go)
				// EXCEPT for URLs/emails, Cyrillic-containing chunks, or paired straight-quoted chunks
				// (e.g. `"C.H.",` or `"ghbdtn",`) where trailing sentence punct is never part of a word!
				sub := text[start : end-sz]
				if isEmailToken(sub) || isURLToken(sub) {
					end -= sz
					continue
				}
				if hasCyrillic(sub) {
					end -= sz
					continue
				}
				if len(sub) >= 2 && sub[0] == '"' && sub[len(sub)-1] == '"' {
					end -= sz
					continue
				}
				goto trimQuotes
			default:
				goto trimQuotes
			}
		}
	trimQuotes:
		// Strip paired straight double quotes wrapping a token (e.g. `"обhf,jnrf"`, `"ghbdtn"`,
		// `"C.H."`, `"https://example.com"`), while preserving unpaired leading `"` on pure-ASCII
		// QWERTY tokens like `"nj` ("Это") / `"rhfy` ("Экран").
		if end-start >= 2 && text[start] == '"' && text[end-1] == '"' {
			start++
			end--
		} else if start < end {
			// In multi-word straight-quoted phrases with Cyrillic (e.g. `"обhf,jnrf текста"`),
			// a leading `"` before a Cyrillic letter or a trailing `"` on a Cyrillic-containing
			// chunk is always a quotation mark, never QWERTY Shift+' ('Э').
			if text[start] == '"' && start+1 < end {
				nextR, _ := utf8.DecodeRuneInString(text[start+1 : end])
				if isCyrillicLetter(nextR) {
					start++
				}
			}
			if start < end && text[end-1] == '"' && hasCyrillic(text[start:end-1]) {
				end--
			}
		}
		if start == prevStart && end == prevEnd {
			break
		}
	}
	return start, end
}

// isPotentialLayoutChunk returns true when a whitespace chunk is pure ASCII,
// contains at least one ASCII letter and no digits, and contains only ASCII
// letters, hyphens, or QWERTY layout punctuation (; ' [ ] , . ` etc.).
func isPotentialLayoutChunk(s string) bool {
	hasASCII := false
	hasLayoutPunct := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 {
			return false
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			hasASCII = true
			continue
		}
		if c == '-' {
			continue
		}
		if isQWERTYLayoutPunct(rune(c)) {
			hasLayoutPunct = true
			continue
		}
		return false
	}
	return hasASCII && hasLayoutPunct
}

// isPotentialMixedLayoutChunk detects a single mid-word Cyrillic <-> ASCII keyboard switch
// containing internal QWERTY layout punctuation strictly inside the ASCII segment
// (e.g. "обhf,jnrf" -> "обработка"), while NEVER swallowing real sentence punctuation
// adjacent to Cyrillic letters (e.g. "привет,world" or "world,привет").
func isPotentialMixedLayoutChunk(s string) bool {
	rs := []rune(s)
	if len(rs) < 5 {
		return false
	}
	cyrCount := 0
	ascLetters := 0
	punctCount := 0
	transitions := 0
	prevKind := 0 // 1 = cyr, 2 = asc/layout-punct
	for i, r := range rs {
		if isCyrillicLetter(r) {
			cyrCount++
			if prevKind != 0 && prevKind != 1 {
				transitions++
			}
			prevKind = 1
			continue
		}
		if isASCIILetter(r) {
			ascLetters++
			if prevKind != 0 && prevKind != 2 {
				transitions++
			}
			prevKind = 2
			continue
		}
		if isQWERTYLayoutPunct(r) {
			// Common sentence separators (.,;:) must sit strictly between ASCII chars,
			// never touching a Cyrillic letter ("привет,world", "world,привет").
			if r == ',' || r == '.' || r == ';' || r == ':' {
				if i == 0 || i+1 >= len(rs) || !isASCIILetter(rs[i-1]) || !isASCIILetter(rs[i+1]) {
					return false
				}
			}
			punctCount++
			if prevKind != 0 && prevKind != 2 {
				transitions++
			}
			prevKind = 2
			continue
		}
		return false
	}
	return transitions == 1 && cyrCount >= 2 && ascLetters >= 2 && punctCount >= 1
}

func hasCyrillic(s string) bool {
	for _, r := range s {
		if isCyrillicLetter(r) {
			return true
		}
	}
	return false
}

func isCyrillicLetter(r rune) bool {
	return (r >= 'а' && r <= 'я') || (r >= 'А' && r <= 'Я') || r == 'ё' || r == 'Ё'
}

func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isAllASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func isPureCyrillicWord(s string) bool {
	hasLetter := false
	for _, r := range s {
		if isCyrillicLetter(r) {
			hasLetter = true
			continue
		}
		if r == '-' || r == '\u2011' {
			continue
		}
		return false
	}
	return hasLetter
}

func isPureLatinWord(s string) bool {
	hasLetter := false
	for _, r := range s {
		if isASCIILetter(r) {
			hasLetter = true
			continue
		}
		if r == '-' || r == '\u2011' || r == '\'' {
			continue
		}
		return false
	}
	return hasLetter
}
