package ruspell

import (
	"html"
	"sort"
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

// isURLToken detects http(s)://, ftp://, www., and domain-like tokens (example.com/path)
// in bounded O(1) time without heap allocations.
func isURLToken(s string) bool {
	if len(s) < 4 {
		return false
	}
	if startsWithURLScheme(s) {
		return true
	}
	// Bare domain or filename with common TLD/extension (e.g. rulemma.ru, example.com/?x=1, file.json)
	hostEnd := len(s)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '/' || c == '?' || c == '#' {
			hostEnd = i
			break
		}
		if c == '@' || i >= 253 {
			return false
		}
	}
	if hostEnd <= 2 {
		return false
	}
	// Must have ASCII alphanumeric host chars only (do not confuse with Russian layout like "k.,k.")
	dotIdx := -1
	for i := 0; i < hostEnd; i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		if c == '.' {
			dotIdx = i
			continue
		}
		return false
	}
	if dotIdx <= 0 || dotIdx >= hostEnd-1 {
		return false
	}
	tldLen := hostEnd - dotIdx - 1
	if tldLen < 2 || tldLen > 6 {
		return false
	}
	var tldBuf [6]byte
	for i := 0; i < tldLen; i++ {
		c := s[dotIdx+1+i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		tldBuf[i] = c
	}
	_, isKnown := knownDomainOrFileExt[string(tldBuf[:tldLen])]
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

// isBadEmailLocalByte reports whether byte b is disallowed in an unquoted email local-part
// (notably ';' which terminates HTML entities like "ghbdtn&nbsp;user@example.com").
func isBadEmailLocalByte(b byte) bool {
	switch b {
	case ';', '<', '>', '"', '(', ')', '[', ']', '\\', ',', '@', ' ', '\t', '\n', '\r':
		return true
	}
	return false
}

// matchRFC5322FWS matches folding whitespace (RFC 5322 §3.2.2: optional CR?LF followed by
// space/tab, or inline space/tab) at text[pos:limit] and returns the advanced byte offset.
// Bare newlines not followed by space/tab are rejected.
func matchRFC5322FWS(text string, pos, limit int) int {
	q := pos
	for q < limit && (text[q] == ' ' || text[q] == '\t') {
		q++
	}
	if q < limit {
		nl := q
		if text[nl] == '\r' && nl+1 < limit && text[nl+1] == '\n' {
			nl += 2
		} else if text[nl] == '\n' {
			nl++
		}
		if nl > q && nl < limit && (text[nl] == ' ' || text[nl] == '\t') {
			q = nl
			for q < limit && (text[q] == ' ' || text[q] == '\t') {
				q++
			}
		}
	}
	return q
}

// isValidEmailLocal validates an RFC 5322 email local-part, accepting either an unquoted
// dot-atom without entity/markup delimiters or a paired quoted-string `"..."` (e.g. `"ghbdtn"@example.com`).
func isValidEmailLocal(local string) bool {
	if len(local) == 0 {
		return false
	}
	if len(local) >= 2 && local[0] == '"' && local[len(local)-1] == '"' {
		inner := local[1 : len(local)-1]
		for i := 0; i < len(inner); {
			c := inner[i]
			if c == '\\' {
				if i+1 >= len(inner) {
					return false
				}
				i += 2
				continue
			}
			if c == '\r' || c == '\n' {
				next := matchRFC5322FWS(inner, i, len(inner))
				if next == i {
					return false
				}
				i = next
				continue
			}
			if c == '"' {
				return false
			}
			i++
		}
		return true
	}
	for i := 0; i < len(local); i++ {
		if isBadEmailLocalByte(local[i]) {
			return false
		}
	}
	return true
}

// matchEmailDomainEnd matches either an RFC 5322 domain-literal ("[192.0.2.1]",
// "[\r\n 192.0.2.1 ]", "[IPv6:2001:db8::1]") or a hostname/IDN ("example.com", "почта.рф")
// starting at text[domStart:limit] and returns its exclusive end byte offset (or 0 if invalid).
func matchEmailDomainEnd(text string, domStart, limit int) int {
	if domStart >= limit {
		return 0
	}
	if limit-domStart > 255 {
		limit = domStart + 255
	}
	// RFC 5322 §3.4.1 domain-literal: "[" *([FWS] dtext) [FWS] "]"
	if text[domStart] == '[' {
		hasSep := false
		hasDtext := false
		q := domStart + 1
		for q < limit {
			if next := matchRFC5322FWS(text, q, limit); next > q {
				q = next
				continue
			}
			c := text[q]
			if c == ']' {
				if hasDtext && hasSep {
					return q + 1
				}
				return 0
			}
			if c < 0x21 || c > 0x7E || c == '[' || c == '\\' || c == '<' || c == '>' {
				return 0
			}
			hasDtext = true
			if c == '.' || c == ':' {
				hasSep = true
			}
			q++
		}
		return 0
	}
	q := domStart
	for q < limit {
		r, sz := utf8.DecodeRuneInString(text[q:limit])
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' {
			q += sz
			continue
		}
		break
	}
	// Strip trailing sentence dots from domain (e.g. `"ghbdtn vbh"@example.com.`).
	for q > domStart && text[q-1] == '.' {
		q--
	}
	if q-domStart < 3 {
		return 0
	}
	dot := strings.LastIndexByte(text[domStart:q], '.')
	if dot <= 0 || dot >= q-domStart-1 {
		return 0
	}
	return q
}

// isEmailToken detects user@domain.tld and RFC 5322 quoted/domain-literal email tokens
// (e.g. `"ghbdtn"@example.com`, `user@[192.0.2.1]`), rejecting embedded HTML entities.
func isEmailToken(s string) bool {
	at := strings.LastIndexByte(s, '@')
	if at <= 0 || at >= len(s)-3 {
		return false
	}
	if !isValidEmailLocal(s[:at]) {
		return false
	}
	return matchEmailDomainEnd(s, at+1, len(s)) == len(s)
}

// isAmpEntityAt reports whether s[i:] starts with the HTML entity "&amp;" (case-insensitive).
func isAmpEntityAt(s string, i int) bool {
	if i+5 > len(s) || s[i] != '&' || s[i+4] != ';' {
		return false
	}
	return (s[i+1] == 'a' || s[i+1] == 'A') &&
		(s[i+2] == 'm' || s[i+2] == 'M') &&
		(s[i+3] == 'p' || s[i+3] == 'P')
}

// findURLBoundary returns the byte offset where a URL candidate terminates before an
// embedded non-&amp; HTML entity (&nbsp;, &mdash;, &#160;...). Non-entity characters inside
// paths/queries (e.g. "https://example.com/«Москва»/ghbdtn?a=1&b=2") stay intact, while
// trailing wrapper quotes right before "&nbsp;" are trimmed cleanly by the caller.
func findURLBoundary(s string) int {
	n := len(s)
	for i := 0; i < n; {
		rel := strings.IndexByte(s[i:], '&')
		if rel < 0 {
			return n
		}
		cand := i + rel
		if isAmpEntityAt(s, cand) {
			i = cand + 5
			continue
		}
		if matchHTMLEntity(s, cand, n, true) > cand {
			return cand
		}
		i = cand + 1
	}
	return n
}

// matchQuotedEmail matches an RFC 5322 email with a quoted-string local-part (which may contain
// spaces and/or a domain-literal, e.g. `"ghbdtn vbh"@example.com`, `"ghbdtn vbh"@[192.0.2.1]`)
// starting at text[start] == '"' in bounded O(1) time.
func matchQuotedEmail(text string, start int, st *htmlScanState) int {
	n := len(text)
	if start+5 >= n || text[start] != '"' {
		return 0
	}
	if !st.hasAtAfter(text, start+1) || !st.hasDQuoteAfter(text, start) {
		return 0
	}
	// RFC 5321 §4.5.3.1.1 caps local-part at 64 octets; allow up to 128 bytes for escapes/UTF-8.
	limit := start + 130
	if limit > n {
		limit = n
	}
	p := start + 1
	for p < limit {
		c := text[p]
		if c == '\\' {
			if p+1 >= limit {
				return 0
			}
			p += 2
			continue
		}
		if c == '\r' || c == '\n' {
			next := matchRFC5322FWS(text, p, limit)
			if next == p {
				return 0
			}
			p = next
			continue
		}
		if c == '"' {
			break
		}
		p++
	}
	if p >= limit || text[p] != '"' || p+1 >= n || text[p+1] != '@' {
		return 0
	}
	return matchEmailDomainEnd(text, p+2, n)
}

// tokenize splits text into word-like tokens while keeping exact byte & rune
// coordinates. It preserves URLs, emails, hashtags/mentions, hyphenated codes,
// and internal QWERTY layout punctuation (e.g. "gj;fkeqcnf", "hf,jnf", "k.,k.").
func tokenize(text string) []token {
	tokens, _ := tokenizeWithStats(text)
	return tokens
}

// tokenizeWithStats runs the lossless tokenizer and also returns the total number of
// DTD scanner transitions (used by linear-time regression tests).
func tokenizeWithStats(text string) ([]token, int) {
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

	emitSegmentCore := func(segStart, segEnd, tStart, tEnd int) {
		seg := text[tStart:tEnd]
		// If segment looks like an ASCII+QWERTY-layout token (has ASCII letters and
		// internal/boundary QWERTY layout punctuation like "hf,jnf", "[jhjij", "gj;fkeqcnf", "k.,k.")
		// OR a mid-word mixed Cyrillic+ASCII layout switch with internal QWERTY punctuation strictly
		// inside the ASCII segment (e.g. "обhf,jnrf" -> "обработка", "ОБHF<JNRF" -> "ОБРАБОТКА",
		// while splitting "привет,world"), keep it intact so layout.go can inspect it cleanly!
		if isPotentialLayoutChunk(seg) || isPotentialMixedLayoutChunk(seg) {
			advance(tStart)
			tokens = append(tokens, makeToken(text, tStart, tEnd, runePos, row, col, tokWord))
			return
		}

		// Standard word extraction inside segment (handles e.g. "привет,мир" or "(слово)" or "RTX-4070")
		j := segStart
		for j < segEnd {
			rj, szj := utf8.DecodeRuneInString(text[j:])
			if !isWordCoreRune(rj) {
				j += szj
				continue
			}
			wStart := j
			j += szj
			for j < segEnd {
				rk, szk := utf8.DecodeRuneInString(text[j:])
				if isWordContinuationRune(rk) {
					j += szk
					continue
				}
				// Allow internal hyphen (ASCII '-' or Unicode non-breaking hyphen U+2011),
				// slash (б/у, 8/256), dot/comma between digits (1.5, 2,6), apostrophe (O'Reilly)
				if (rk == '-' || rk == '\u2011' || rk == '/' || rk == '\'' || rk == '’') && j+szk < segEnd {
					nextR, _ := utf8.DecodeRuneInString(text[j+szk:])
					if isWordCoreRune(nextR) {
						j += szk
						continue
					}
				}
				if (rk == '.' || rk == ',') && j+szk < segEnd {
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
				// Trailing '#' in pure ASCII letter tech tokens (C#, F#, A#) when not followed
				// by a letter, digit, or another '#' (keeps inline hashtags / fragments split).
				if rk == '#' && j > wStart {
					asciiAlpha := true
					for p := wStart; p < j; p++ {
						ch := text[p]
						if !((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z')) {
							asciiAlpha = false
							break
						}
					}
					if asciiAlpha {
						if j+szk >= segEnd {
							j += szk
							continue
						}
						nextR, _ := utf8.DecodeRuneInString(text[j+szk:])
						if !unicode.IsLetter(nextR) && !unicode.IsDigit(nextR) && nextR != '#' {
							j += szk
							continue
						}
					}
				}
				break
			}
			advance(wStart)
			tokens = append(tokens, makeToken(text, wStart, j, runePos, row, col, tokWord))
		}
	}

	emitTextSegment := func(segStart, segEnd int, checkSpecial bool) {
		tStart, tEnd := trimOuterSentencePunct(text, segStart, segEnd)
		if tStart >= tEnd {
			return
		}
		seg := text[tStart:tEnd]
		if checkSpecial {
			if isEmailToken(seg) {
				advance(tStart)
				tokens = append(tokens, makeToken(text, tStart, tEnd, runePos, row, col, tokEmail))
				return
			}
			if isURLToken(seg) {
				advance(tStart)
				tokens = append(tokens, makeToken(text, tStart, tEnd, runePos, row, col, tokURL))
				return
			}
			if (seg[0] == '#' || seg[0] == '@') && len(seg) > 1 {
				advance(tStart)
				tokens = append(tokens, makeToken(text, tStart, tEnd, runePos, row, col, tokTag))
				return
			}
		}
		emitSegmentCore(segStart, segEnd, tStart, tEnd)
	}

	i := 0
	var htmlState htmlScanState
	for i < n {
		r, sz := utf8.DecodeRuneInString(text[i:])
		if unicode.IsSpace(r) {
			i += sz
			continue
		}
		if text[i] == '<' {
			if urlEnd := matchAngleAutolink(text, i, &htmlState); urlEnd > i {
				advance(i)
				tokens = append(tokens, makeToken(text, i, urlEnd, runePos, row, col, tokURL))
				i = urlEnd
				continue
			}
			if tagEnd := matchHTMLTagSpan(text, i, &htmlState); tagEnd > i {
				advance(i)
				tokens = append(tokens, makeToken(text, i, tagEnd, runePos, row, col, tokTag))
				i = tagEnd
				continue
			}
		}
		if text[i] == '(' && i > 0 && text[i-1] == ']' {
			if dStart, dEnd, nextPos := matchMarkdownLinkDest(text, i, &htmlState); dEnd > dStart {
				advance(dStart)
				tokens = append(tokens, makeToken(text, dStart, dEnd, runePos, row, col, tokURL))
				i = nextPos
				continue
			}
		}
		if text[i] == '&' {
			if entEnd := matchHTMLEntity(text, i, n, false); entEnd > i {
				advance(i)
				tokens = append(tokens, makeToken(text, i, entEnd, runePos, row, col, tokTag))
				i = entEnd
				continue
			}
		}
		if text[i] == '"' {
			if emEnd := matchQuotedEmail(text, i, &htmlState); emEnd > i {
				advance(i)
				tokens = append(tokens, makeToken(text, i, emEnd, runePos, row, col, tokEmail))
				i = emEnd
				continue
			}
		}

		// Find non-whitespace chunk, stopping cleanly before embedded angle autolinks,
		// HTML/XML tags, Markdown link destinations ("](url)"), or quoted emails.
		// Delimited embedded URLs ("url=https://...", "текст=example.com/...") and HTML/XML
		// entities inside the chunk are split only AFTER whole-chunk email/URL/tag
		// classification so valid emails like "ghbdtn=www.foo@example.com" and quoted/schemeless
		// URLs ("«https://example.com/?a=1&amp;b=2»", "example.com/?x=1&amp;y=2") stay intact.
		chunkStart := i
		wrappedURLKnown := false
		chunkStartsWrappedURL := false
		for i < n {
			if i > chunkStart {
				if text[i] == '<' && (matchAngleAutolink(text, i, &htmlState) > i || matchHTMLTagSpan(text, i, &htmlState) > i) {
					break
				}
				if text[i] == '"' && matchQuotedEmail(text, i, &htmlState) > i {
					break
				}
				if text[i] == '(' && text[i-1] == ']' {
					if !wrappedURLKnown {
						chunkStartsWrappedURL = startsWithWrappedURLScheme(text[chunkStart:n])
						wrappedURLKnown = true
					}
					if !chunkStartsWrappedURL {
						if _, dEnd, _ := matchMarkdownLinkDest(text, i, &htmlState); dEnd > i {
							break
						}
					}
				}
				// Keep unquoted RFC 5322 domain-literal emails with internal FWS spaces intact
				// (e.g. "ghbdtn@[ 192.0.2.1 ]").
				if text[i] == '@' && i+1 < n && text[i+1] == '[' {
					if domEnd := matchEmailDomainEnd(text, i+1, n); domEnd > i+1 {
						i = domEnd
						continue
					}
				}
				// Keep complete XML/HTML entity references intact inside a chunk even when
				// a valid XML 1.0 NameChar is Unicode whitespace (e.g. U+1680 in "abc&ghbdtn\u1680vbh;").
				if text[i] == '&' {
					if entEnd := matchHTMLEntity(text, i, n, false); entEnd > i {
						i = entEnd
						continue
					}
				}
			}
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

		// 1. Check whole-chunk special classes (email first, then URL, then #tag / @mention)
		if isEmailToken(chunk) {
			advance(tStart)
			tokens = append(tokens, makeToken(text, tStart, tEnd, runePos, row, col, tokEmail))
			continue
		}
		hasChunkAmp := strings.IndexByte(text[chunkStart:chunkEnd], '&') >= 0
		if isURLToken(chunk) && (!hasChunkAmp || findURLBoundary(chunk) == len(chunk)) {
			advance(tStart)
			tokens = append(tokens, makeToken(text, tStart, tEnd, runePos, row, col, tokURL))
			continue
		}
		if (chunk[0] == '#' || chunk[0] == '@') && len(chunk) > 1 {
			advance(tStart)
			tokens = append(tokens, makeToken(text, tStart, tEnd, runePos, row, col, tokTag))
			continue
		}

		// 2. If the non-email/non-URL chunk contains embedded HTML/XML entities or a delimited
		//    embedded URL ("ghbdtn&nbsp;vbh", "слово&nbsp;«https://example.com/?a=1&amp;x»&nbsp;ghbdtn",
		//    "url=https://example.com/search?flags=a&unused;ghbdtn",
		//    "текст=example.com/?a=1&unused;ghbdtn"), split them in one linear forward pass so
		//    URLs stay tokURL and entities become tokTag spans.
		if hasChunkAmp || hasEmbeddedURLHint(text[chunkStart:chunkEnd]) {
			layoutCandidate := !hasChunkAmp && isPotentialLayoutChunk(chunk)
			pos := chunkStart
			emittedAny := false
			for pos < chunkEnd {
				// Scan optional leading wrapper punctuation once at segment start and check whether
				// text[pos:] starts a URL, keeping its "&amp;" and non-HTML5 "&unused;" intact while
				// stopping before closing quotes/guillemets or HTML5 entities (&nbsp;...).
				if uStart, uEnd, urlEnd, ok := matchLeadingWrappedURL(text, pos, chunkEnd); ok {
					advance(uStart)
					tokens = append(tokens, makeToken(text, uStart, uEnd, runePos, row, col, tokURL))
					pos = urlEnd
					emittedAny = true
					continue
				}
				// Find the earliest embedded HTML/XML entity or delimited embedded URL in [pos, chunkEnd).
				kind := 0 // 1 = entity, 2 = embedded URL
				evStart := -1
				evEnd := 0
				evNext := 0
				scan := pos
				for scan < chunkEnd {
					if text[scan] == '&' {
						if e := matchHTMLEntity(text, scan, chunkEnd, false); e > scan {
							kind = 1
							evStart = scan
							evEnd = e
							evNext = e
							break
						}
					}
					if scan > pos {
						prevR, _ := utf8.DecodeLastRuneInString(text[pos:scan])
						if isEmbeddedURLDelim(prevR) && (!layoutCandidate || startsWithURLScheme(text[scan:chunkEnd])) {
							if uEnd, urlEnd, ok := matchURLAt(text, scan, chunkEnd); ok {
								kind = 2
								evStart = scan
								evEnd = uEnd
								evNext = urlEnd
								break
							}
						}
					}
					_, ssz := utf8.DecodeRuneInString(text[scan:chunkEnd])
					scan += ssz
				}
				if kind == 0 {
					if !emittedAny {
						emitSegmentCore(chunkStart, chunkEnd, tStart, tEnd)
					} else {
						emitTextSegment(pos, chunkEnd, true)
					}
					break
				}
				if evStart > pos {
					emitTextSegment(pos, evStart, true)
				}
				advance(evStart)
				if kind == 1 {
					tokens = append(tokens, makeToken(text, evStart, evEnd, runePos, row, col, tokTag))
				} else {
					tokens = append(tokens, makeToken(text, evStart, evEnd, runePos, row, col, tokURL))
				}
				pos = evNext
				emittedAny = true
			}
			continue
		}

		// 3. Fast path for ordinary chunks without embedded entities or URL hints.
		emitSegmentCore(chunkStart, chunkEnd, tStart, tEnd)
	}

	stripPairedOuterQuotes(text, tokens)
	return tokens, htmlState.dtdSteps
}

// isQuoteLeftCloseRune reports whether r immediately before '"' indicates a closing quote.
func isQuoteLeftCloseRune(r rune) bool {
	if unicode.IsLetter(r) || unicode.IsDigit(r) {
		return true
	}
	switch r {
	case '.', ',', ';', ':', '!', '?', '…', ')', ']', '}', '»', '”', '+':
		return true
	}
	return false
}

// isQuoteRightOpenRune reports whether r immediately after '"' indicates an opening quote.
func isQuoteRightOpenRune(r rune) bool {
	if unicode.IsLetter(r) || unicode.IsDigit(r) {
		return true
	}
	switch r {
	case '(', '[', '{', '«', '„', '“', '#', '@':
		return true
	}
	return false
}

// trailingQuoteCut returns the byte index of a closing '"' at the end of a tokWord
// (optionally followed only by trailing sentence punctuation [.,;:]), or -1 if absent.
func trailingQuoteCut(s string) int {
	end := len(s)
	for end > 0 {
		b := s[end-1]
		if b == '.' || b == ',' || b == ';' || b == ':' {
			end--
		} else {
			break
		}
	}
	if end >= 2 && s[end-1] == '"' {
		return end - 1
	}
	return -1
}

func reclassifyAfterQuoteStrip(tok *token) {
	if tok.Kind != tokWord || len(tok.Text) == 0 {
		return
	}
	if isEmailToken(tok.Text) {
		tok.Kind = tokEmail
	} else if isURLToken(tok.Text) {
		tok.Kind = tokURL
	}
}

// stripPairedOuterQuotes strips matching outer straight '"' pairs spanning multiple tokens
// on the same line (e.g. `"ghbdtn vbh"`, `"vbh ghbdtn"`, `"ghbdtn, vbh!"`, `08 "Greige topaz"`)
// in a single linear O(N) pass, while keeping genuinely unpaired leading '"' on pure-ASCII
// QWERTY tokens such as `"nj` ("Это") / `"rhfy` ("Экран") and skipping tokTag/tokURL/tokEmail spans.
func stripPairedOuterQuotes(text string, tokens []token) {
	if len(tokens) == 0 || strings.IndexByte(text, '"') < 0 {
		return
	}
	// Stack entries: token index >= 0 for a tokWord whose leading '"' may be stripped,
	// or -1 for an opening '"' already residing in a non-markup gap (e.g. `"слово"`).
	var openStack []int
	stripOpener := func(openIdx int) {
		if openIdx < 0 {
			return
		}
		ot := &tokens[openIdx]
		if ot.Kind == tokWord && len(ot.Text) > 1 && ot.Text[0] == '"' {
			ot.ByteStart++
			ot.RunePos++
			ot.Col++
			ot.RuneLen--
			ot.Text = text[ot.ByteStart:ot.ByteEnd]
			reclassifyAfterQuoteStrip(ot)
		}
	}
	scanGap := func(from, to int) {
		for p := from; p < to; p++ {
			c := text[p]
			if c == '\n' || c == '\r' {
				openStack = openStack[:0]
				continue
			}
			if c != '"' {
				continue
			}
			leftClose := false
			if p > 0 {
				lr, _ := utf8.DecodeLastRuneInString(text[:p])
				leftClose = isQuoteLeftCloseRune(lr)
			}
			rightOpen := false
			if p+1 < len(text) {
				rr, _ := utf8.DecodeRuneInString(text[p+1:])
				rightOpen = isQuoteRightOpenRune(rr)
			}
			switch {
			case rightOpen && !leftClose:
				openStack = append(openStack, -1)
			case leftClose && !rightOpen:
				if len(openStack) > 0 {
					top := openStack[len(openStack)-1]
					openStack = openStack[:len(openStack)-1]
					stripOpener(top)
				}
			}
		}
	}

	prevEnd := 0
	for i := range tokens {
		tok := &tokens[i]
		if tok.ByteStart > prevEnd {
			scanGap(prevEnd, tok.ByteStart)
		}
		prevEnd = tok.ByteEnd
		// Reset per-line quote pairing if a protected multiline span (e.g. HTML comment/tag
		// "<!-- x\ny -->" or RFC 5322 folded email) contains a newline, without scanning its quotes.
		if strings.ContainsAny(tok.Text, "\n\r") {
			openStack = openStack[:0]
		}
		if tok.Kind != tokWord || len(tok.Text) <= 1 {
			continue
		}
		// Any token that starts with '"' (and was not already stripped as a single-token `"..."`)
		// pushes an opener candidate onto the per-line stack.
		if tok.Text[0] == '"' {
			openStack = append(openStack, i)
		}
		if qCut := trailingQuoteCut(tok.Text); qCut > 0 && len(openStack) > 0 {
			top := openStack[len(openStack)-1]
			openStack = openStack[:len(openStack)-1]
			stripOpener(top)
			// Recompute cut relative to tok.Text in case top == i (stripped leading '"').
			if qCut2 := trailingQuoteCut(tok.Text); qCut2 > 0 {
				removed := len(tok.Text) - qCut2 // all ASCII ('"' and optional [.,;:])
				tok.ByteEnd -= removed
				tok.RuneLen -= removed
				tok.Text = text[tok.ByteStart:tok.ByteEnd]
				reclassifyAfterQuoteStrip(tok)
			}
		}
	}
	if prevEnd < len(text) {
		scanGap(prevEnd, len(text))
	}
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
// chars if the chunk is an ASCII layout candidate) in strictly O(end-start) time.
func trimOuterSentencePunct(text string, start, end int) (int, int) {
	// Outer punctuation trimmed below is never Cyrillic, so chunkHasCyr is invariant across
	// all iterations and computed lazily at most once per chunk.
	cyrKnown := false
	chunkHasCyr := false
	getHasCyr := func() bool {
		if !cyrKnown {
			chunkHasCyr = hasCyrillic(text[start:end])
			cyrKnown = true
		}
		return chunkHasCyr
	}

	// Single-pass lazy email metadata so repeated trailing punctuation (e.g. ".!.!...")
	// never rescans the prefix in O(N^2), supporting quoted local-parts and [domain-literals].
	emailKnown := false
	atIdx := -1
	lastBadLocal := -1
	quotedLocalStart := -1
	literalDomainEnd := -1
	validDomainEnd := -1
	firstDotAfterAt := -1
	isEmailCore := func(s, e int) bool {
		if !emailKnown {
			emailKnown = true
			rel := strings.LastIndexByte(text[start:end], '@')
			if rel >= 0 {
				candAt := start + rel
				atIdx = candAt
				for i := candAt - 1; i >= start; i-- {
					if isBadEmailLocalByte(text[i]) {
						lastBadLocal = i
						break
					}
				}
				if candAt >= start+2 && text[candAt-1] == '"' {
					for i := candAt - 2; i >= start; i-- {
						c := text[i]
						if c == '\r' || c == '\n' {
							break
						}
						if c == '"' {
							bs := 0
							for k := i - 1; k >= start && text[k] == '\\'; k-- {
								bs++
							}
							if bs%2 == 0 {
								quotedLocalStart = i
								break
							}
						}
					}
				}
				if candAt+1 < end && text[candAt+1] == '[' {
					literalDomainEnd = matchEmailDomainEnd(text, candAt+1, end)
				} else {
					p := candAt + 1
					for p < end {
						r, sz := utf8.DecodeRuneInString(text[p:end])
						if r == '.' {
							if firstDotAfterAt < 0 && p >= candAt+2 {
								firstDotAfterAt = p
							}
							p += sz
							continue
						}
						if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' {
							p += sz
							continue
						}
						break
					}
					validDomainEnd = p
				}
			}
		}
		if atIdx <= s {
			return false
		}
		domainOK := (literalDomainEnd > 0 && e == literalDomainEnd) ||
			(e <= validDomainEnd && atIdx < e-3 && firstDotAfterAt >= atIdx+2 && firstDotAfterAt <= e-2)
		if !domainOK {
			return false
		}
		return lastBadLocal < s || (quotedLocalStart >= 0 && quotedLocalStart == s)
	}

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
				// Strip the entire contiguous trailing run of [.,;:] in one O(1) check.
				coreEnd := end - sz
				for coreEnd > start {
					b := text[coreEnd-1]
					if b == '.' || b == ',' || b == ';' || b == ':' {
						coreEnd--
					} else {
						break
					}
				}
				prevBeforePunct, _ := utf8.DecodeLastRuneInString(text[start:coreEnd])
				if prevBeforePunct == ')' || prevBeforePunct == '»' || prevBeforePunct == '”' ||
					getHasCyr() ||
					(coreEnd-start >= 2 && text[start] == '"' && text[coreEnd-1] == '"') ||
					(coreEnd-start >= 2 && text[coreEnd-1] == '"' && (isEmailCore(start, coreEnd-1) || isURLToken(text[start:coreEnd-1]))) ||
					isEmailCore(start, coreEnd) ||
					isURLToken(text[start:coreEnd]) {
					end = coreEnd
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
			if start < end && text[end-1] == '"' && getHasCyr() {
				end--
			}
			// Strip an unpaired outer '"' strictly when the remaining core is a recognized URL/filename
			// or email (e.g. `result.jpg"` -> tokURL `result.jpg`, `"result.jpg` -> tokURL `result.jpg`),
			// without disturbing quoted-local emails (`"ghbdtn"@example.com`) or QWERTY tokens (`"nj`).
			if end-start >= 2 && text[end-1] == '"' && (isEmailCore(start, end-1) || isURLToken(text[start:end-1])) {
				end--
			}
			if end-start >= 2 && text[start] == '"' && (isEmailCore(start+1, end) || isURLToken(text[start+1:end])) {
				start++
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
// (e.g. "обhf,jnrf" -> "обработка", "ОБHF<JNRF" -> "ОБРАБОТКА"), while NEVER swallowing
// real sentence punctuation adjacent to Cyrillic letters (e.g. "привет,world" or "world,привет").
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

// matchHTMLEntity matches a numeric or named HTML/XML character/entity reference at
// text[start:limit] (e.g. "&nbsp;", "&lt;", "&mdash;", "&#160;", "&#xA0;", "&ghbdtn;")
// and returns the byte index after ';'.
// When strictHTML5 is true (used to find boundaries inside URLs), only numeric references
// and exact WHATWG HTML5 named entities are matched so URL query segments such as
// "?flags=a&unused;ghbdtn" or "&notused;ghbdtn" stay intact. When strictHTML5 is false
// (general text and XML), any W3C XML 1.0 §4.1 EntityRef ('&' Name ';') is matched.
func matchHTMLEntity(text string, start, limit int, strictHTML5 bool) int {
	if start+2 >= limit || text[start] != '&' {
		return 0
	}
	p := start + 1
	if text[p] == '#' {
		p++
		if p >= limit {
			return 0
		}
		if text[p] == 'x' || text[p] == 'X' {
			p++
			digits := 0
			for p < limit {
				c := text[p]
				if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
					p++
					digits++
				} else {
					break
				}
			}
			if digits >= 1 && p < limit && text[p] == ';' {
				return p + 1
			}
			return 0
		}
		digits := 0
		for p < limit && text[p] >= '0' && text[p] <= '9' {
			p++
			digits++
		}
		if digits >= 1 && p < limit && text[p] == ';' {
			return p + 1
		}
		return 0
	}
	if strictHTML5 {
		// Named HTML5 entity: validate exact WHATWG HTML5 named character reference via stdlib
		// html.UnescapeString plus the two multi-codepoint entities ("&nLt;", "&nGt;") omitted
		// from Go's html/entity.go.
		if !((text[p] >= 'a' && text[p] <= 'z') || (text[p] >= 'A' && text[p] <= 'Z')) {
			return 0
		}
		p++
		n := 1
		for p < limit && n < 32 {
			c := text[p]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
				p++
				n++
			} else {
				break
			}
		}
		if n >= 2 && p < limit && text[p] == ';' {
			ent := text[start : p+1]
			if ent == "&nLt;" || ent == "&nGt;" {
				return p + 1
			}
			// Reject legacy prefix matches (e.g. "&notused;" -> "¬used;") where the trailing ';'
			// survives in the decoded string with length > 1; only "&semi;" validly decodes to ";".
			if u := html.UnescapeString(ent); u != ent && (u == ";" || u[len(u)-1] != ';') {
				return p + 1
			}
		}
		return 0
	}
	// General text / XML 1.0 §4.1 EntityRef: '&' Name ';' (NameStartChar NameChar*).
	// Covers all 2,123 HTML5 named entities plus custom/Unicode XML DTD entities
	// (e.g. "&ghbdtn;", "&x;", "&моя_сущность;").
	sr, ssz := utf8.DecodeRuneInString(text[p:limit])
	if !isXMLTagStartRune(sr) {
		return 0
	}
	p += ssz
	for p < limit {
		r, sz := utf8.DecodeRuneInString(text[p:limit])
		if isHTMLTagNameRune(r) {
			p += sz
		} else {
			break
		}
	}
	if p < limit && text[p] == ';' {
		return p + 1
	}
	return 0
}

const (
	dtdFailOutside uint8 = 1 << iota
	dtdFailInBracket
	dtdFailAfterBracket
)

type dtdVisit struct {
	pos int
	bit uint8
}

// htmlScanState tracks lazy delimiter indices and failed DTD states so HTML/XML/Markdown
// scanning stays bounded at O(N) state transitions (O(N log N) worst-case with binary-searched
// delimiter slices) without ever poisoning later valid markup after an unclosed quote,
// declaration, or malformed tag.
type htmlScanState struct {
	initGT          bool
	lastGT          int
	initDQuote      bool
	lastDQuote      int
	initSQuote      bool
	lastSQuote      int
	initAt          bool
	lastAt          int
	initRBracket    bool
	lastRBracket    int
	initRParen      bool
	lastRParen      int
	initPIEnds      bool
	piEnds          []int
	initCommentEnds bool
	commentEnds     []int
	initDQuotes     bool
	dquotes         []int
	initSQuotes     bool
	squotes         []int
	dtdFailed       []uint8
	dtdSteps        int
}

func (st *htmlScanState) hasGTAfter(text string, pos int) bool {
	if !st.initGT {
		st.lastGT = strings.LastIndexByte(text, '>')
		st.initGT = true
	}
	return st.lastGT > pos
}

func (st *htmlScanState) hasDQuoteAfter(text string, pos int) bool {
	if !st.initDQuote {
		st.lastDQuote = strings.LastIndexByte(text, '"')
		st.initDQuote = true
	}
	return st.lastDQuote > pos
}

func (st *htmlScanState) hasSQuoteAfter(text string, pos int) bool {
	if !st.initSQuote {
		st.lastSQuote = strings.LastIndexByte(text, '\'')
		st.initSQuote = true
	}
	return st.lastSQuote > pos
}

func (st *htmlScanState) hasAtAfter(text string, pos int) bool {
	if !st.initAt {
		st.lastAt = strings.LastIndexByte(text, '@')
		st.initAt = true
	}
	return st.lastAt > pos
}

func (st *htmlScanState) hasRBracketAfter(text string, pos int) bool {
	if !st.initRBracket {
		st.lastRBracket = strings.LastIndexByte(text, ']')
		st.initRBracket = true
	}
	return st.lastRBracket > pos
}

func (st *htmlScanState) hasRParenAfter(text string, pos int) bool {
	if !st.initRParen {
		st.lastRParen = strings.LastIndexByte(text, ')')
		st.initRParen = true
	}
	return st.lastRParen > pos
}

func (st *htmlScanState) findPIEndAfter(text string, pos int) int {
	if !st.initPIEnds {
		st.initPIEnds = true
		for off := 0; off < len(text); {
			rel := strings.Index(text[off:], "?>")
			if rel < 0 {
				break
			}
			st.piEnds = append(st.piEnds, off+rel)
			off += rel + 2
		}
	}
	idx := sort.SearchInts(st.piEnds, pos)
	if idx < len(st.piEnds) {
		return st.piEnds[idx]
	}
	return -1
}

func (st *htmlScanState) findCommentEndAfter(text string, pos int) int {
	if !st.initCommentEnds {
		st.initCommentEnds = true
		for off := 0; off < len(text); {
			rel := strings.Index(text[off:], "-->")
			if rel < 0 {
				break
			}
			st.commentEnds = append(st.commentEnds, off+rel)
			off += rel + 3
		}
	}
	idx := sort.SearchInts(st.commentEnds, pos)
	if idx < len(st.commentEnds) {
		return st.commentEnds[idx]
	}
	return -1
}

func (st *htmlScanState) findDQuoteAfter(text string, pos int) int {
	if !st.initDQuotes {
		st.initDQuotes = true
		for off := 0; off < len(text); {
			rel := strings.IndexByte(text[off:], '"')
			if rel < 0 {
				break
			}
			st.dquotes = append(st.dquotes, off+rel)
			off += rel + 1
		}
	}
	idx := sort.SearchInts(st.dquotes, pos+1)
	if idx < len(st.dquotes) {
		return st.dquotes[idx]
	}
	return -1
}

func (st *htmlScanState) findSQuoteAfter(text string, pos int) int {
	if !st.initSQuotes {
		st.initSQuotes = true
		for off := 0; off < len(text); {
			rel := strings.IndexByte(text[off:], '\'')
			if rel < 0 {
				break
			}
			st.squotes = append(st.squotes, off+rel)
			off += rel + 1
		}
	}
	idx := sort.SearchInts(st.squotes, pos+1)
	if idx < len(st.squotes) {
		return st.squotes[idx]
	}
	return -1
}

func isEmbeddedURLDelim(r rune) bool {
	switch r {
	case '(', '[', '{', '«', '„', '“', '"', '\'', '=', ':', ',', ';', '—', '–', '•', '>':
		return true
	}
	return false
}

func hasEmbeddedURLHint(s string) bool {
	if strings.IndexByte(s, '.') < 0 && !strings.Contains(s, "://") {
		return false
	}
	for _, r := range s {
		if isEmbeddedURLDelim(r) {
			return true
		}
	}
	return false
}

func startsWithWrappedURLScheme(s string) bool {
	p := 0
	for p < len(s) {
		r, sz := utf8.DecodeRuneInString(s[p:])
		switch r {
		case '(', '«', '„', '“', '—', '–', '•', '"':
			p += sz
		default:
			return startsWithURLScheme(s[p:])
		}
	}
	return false
}

func matchURLAt(text string, start, limit int) (uEnd, urlEnd int, ok bool) {
	if start >= limit || !isURLToken(text[start:limit]) {
		return 0, 0, false
	}
	rawEnd := start + findURLBoundary(text[start:limit])
	trimEnd := rawEnd
	for trimEnd > start {
		ur, usz := utf8.DecodeLastRuneInString(text[start:trimEnd])
		switch ur {
		case ')', '»', '“', '”', '!', '?', '…', '—', '–', '"', '.', ',', ';', ':':
			trimEnd -= usz
		default:
			goto doneTrim
		}
	}
doneTrim:
	if trimEnd > start && isURLToken(text[start:trimEnd]) {
		return trimEnd, rawEnd, true
	}
	return 0, 0, false
}

func matchLeadingWrappedURL(text string, pos, limit int) (uStart, uEnd, urlEnd int, ok bool) {
	peek := pos
	for peek < limit {
		pr, psz := utf8.DecodeRuneInString(text[peek:limit])
		switch pr {
		case '(', '«', '„', '“', '—', '–', '•', '"':
			peek += psz
		default:
			goto donePeek
		}
	}
donePeek:
	uEnd, urlEnd, ok = matchURLAt(text, peek, limit)
	if !ok {
		return 0, 0, 0, false
	}
	return peek, uEnd, urlEnd, true
}

func startsWithAutolinkScheme(s string) bool {
	if startsWithURLScheme(s) {
		return true
	}
	if len(s) < 7 {
		return false
	}
	var buf [7]byte
	for i := 0; i < 7; i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		buf[i] = c
	}
	return string(buf[:]) == "mailto:"
}

// matchAngleAutolink matches an angle-bracketed URI or email autolink ("<https://...>",
// "<mailto:...>", "<www....>", "<user@example.com>") starting at text[start] == '<' in
// strictly O(N) time without affecting QWERTY layout tokens like "<fyr", "<jkmit", or "ОБHF<JNRF".
func matchAngleAutolink(text string, start int, st *htmlScanState) int {
	n := len(text)
	if start+5 >= n || text[start] != '<' || !st.hasGTAfter(text, start) {
		return 0
	}
	if startsWithAutolinkScheme(text[start+1:]) {
		q := start + 1
		for q < n {
			c := text[q]
			if c == '>' {
				if q > start+4 {
					return q + 1
				}
				return 0
			}
			if c == '<' || c <= 0x20 {
				return 0
			}
			if c >= 0x80 {
				r, sz := utf8.DecodeRuneInString(text[q:])
				if unicode.IsSpace(r) {
					return 0
				}
				q += sz
				continue
			}
			q++
		}
		return 0
	}
	if st.hasAtAfter(text, start) {
		limit := start + 322
		if limit > n {
			limit = n
		}
		q := start + 1
		for q < limit {
			c := text[q]
			if c == '>' {
				if isEmailToken(text[start+1 : q]) {
					return q + 1
				}
				return 0
			}
			if c == '<' || c <= 0x20 {
				return 0
			}
			if c >= 0x80 {
				r, sz := utf8.DecodeRuneInString(text[q:])
				if unicode.IsSpace(r) {
					return 0
				}
				q += sz
				continue
			}
			q++
		}
	}
	return 0
}

func hasKnownFileOrDomainExt(base string) bool {
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || dot >= len(base)-1 {
		return false
	}
	extLen := len(base) - dot - 1
	if extLen < 2 || extLen > 6 {
		return false
	}
	var buf [6]byte
	for i := 0; i < extLen; i++ {
		c := base[dot+1+i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		} else if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return false
		}
		buf[i] = c
	}
	_, ok := knownDomainOrFileExt[string(buf[:extLen])]
	return ok
}

func hasLetterOrDigit(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// isMarkdownLinkDest reports whether dest is a URL, relative path, filename with known
// extension, or query/anchor suitable for protection inside a Markdown link target "](...)"
// (supporting both ASCII and Cyrillic paths/filenames while keeping ordinary prose in
// parentheses like "[слово](могозин)" available to the spellchecker).
func isMarkdownLinkDest(dest string) bool {
	if len(dest) == 0 {
		return false
	}
	if startsWithAutolinkScheme(dest) || isURLToken(dest) {
		return true
	}
	if strings.HasPrefix(dest, "/") || strings.HasPrefix(dest, "./") ||
		strings.HasPrefix(dest, "../") || strings.HasPrefix(dest, "#") ||
		strings.HasPrefix(dest, "?") {
		return true
	}
	base := dest
	if qIdx := strings.IndexAny(dest, "?#"); qIdx > 0 {
		if qIdx < len(dest)-1 || dest[qIdx] == '#' {
			return true
		}
		base = dest[:qIdx]
	}
	if hasKnownFileOrDomainExt(base) {
		return true
	}
	if strings.IndexByte(base, '/') >= 0 && hasLetterOrDigit(base) {
		return true
	}
	return false
}

// matchMarkdownLinkDest matches a Markdown link destination starting at '(' immediately after ']',
// supporting both angle-bracketed "](<...>)" and balanced parenthesized "](...)" forms with
// optional quoted titles. Returns (destStart, destEnd, nextPos) where nextPos skips the closing
// ')' when no title follows, or stops right after the URL when a quoted title follows so the
// title still gets spellchecked.
func matchMarkdownLinkDest(text string, openParen int, st *htmlScanState) (int, int, int) {
	n := len(text)
	if openParen <= 0 || openParen+2 >= n || text[openParen-1] != ']' || text[openParen] != '(' {
		return 0, 0, 0
	}
	if !st.hasRParenAfter(text, openParen) {
		return 0, 0, 0
	}
	q := openParen + 1
	for q < n && (text[q] == ' ' || text[q] == '\t') {
		q++
	}
	if q >= n {
		return 0, 0, 0
	}
	// Angle-bracket destination: ](<url>) or ](<url> "title")
	if text[q] == '<' {
		if !st.hasGTAfter(text, q) {
			return 0, 0, 0
		}
		angleStart := q
		q++
		for q < n {
			c := text[q]
			if c == '>' {
				break
			}
			if c == '\r' || c == '\n' || c == '<' {
				return 0, 0, 0
			}
			if c == '\\' && q+1 < n {
				q += 2
				continue
			}
			q++
		}
		if q >= n || text[q] != '>' {
			return 0, 0, 0
		}
		inner := text[angleStart+1 : q]
		if !isMarkdownLinkDest(inner) {
			return 0, 0, 0
		}
		afterAngle := q + 1
		r := afterAngle
		for r < n && (text[r] == ' ' || text[r] == '\t') {
			r++
		}
		if r < n && text[r] == ')' {
			return angleStart, afterAngle, r + 1
		}
		if r > afterAngle && r < n && (text[r] == '"' || text[r] == '\'') {
			return angleStart, afterAngle, afterAngle
		}
		return 0, 0, 0
	}

	// Bare parenthesized destination: ](url) or ](url "title"), tracking balanced nested parens.
	const maxParenDepth = 8
	dStart := q
	parenDepth := 0
	for q < n {
		c := text[q]
		if c == '\\' && q+1 < n && text[q+1] >= 0x21 && text[q+1] <= 0x7E {
			q += 2
			continue
		}
		if c == '(' {
			parenDepth++
			if parenDepth > maxParenDepth {
				return 0, 0, 0
			}
			q++
			continue
		}
		if c == ')' {
			if parenDepth == 0 {
				break
			}
			parenDepth--
			q++
			continue
		}
		if c <= 0x20 {
			break
		}
		if c >= 0x80 {
			r, sz := utf8.DecodeRuneInString(text[q:])
			if unicode.IsSpace(r) {
				break
			}
			q += sz
			continue
		}
		q++
	}
	if parenDepth != 0 || q <= dStart {
		return 0, 0, 0
	}
	dEnd := q
	if !isMarkdownLinkDest(text[dStart:dEnd]) {
		return 0, 0, 0
	}
	if q < n && text[q] == ')' {
		return dStart, dEnd, q + 1
	}
	r := q
	for r < n && (text[r] == ' ' || text[r] == '\t') {
		r++
	}
	if r < n && text[r] == ')' {
		return dStart, dEnd, r + 1
	}
	if r > q && r < n && (text[r] == '"' || text[r] == '\'') {
		return dStart, dEnd, dEnd
	}
	return 0, 0, 0
}

func isASCIISpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

// isHTMLAttrNameRune matches HTML5 §13.1.2.3 attribute name characters:
// everything except C0/C1 controls (U+0000..U+001F, U+007F..U+009F), ASCII space (U+0020),
// Unicode noncharacters, and tag delimiters ('"', '\'', '>', '<', '/', '=').
// Non-ASCII whitespace such as U+00A0 (NBSP) is valid inside HTML5 attribute names.
func isHTMLAttrNameRune(r rune) bool {
	if r <= 0x20 || (r >= 0x7F && r <= 0x9F) {
		return false
	}
	if (r >= 0xFDD0 && r <= 0xFDEF) || (r&0xFFFE) == 0xFFFE {
		return false
	}
	switch r {
	case '"', '\'', '>', '<', '/', '=':
		return false
	}
	return true
}

// isXMLTagStartRune matches W3C XML 1.0 Fifth Edition §2.3 NameStartChar
// (covers ASCII HTML5/SVG/MathML tags and all valid Unicode XML tags such as `<поле>`, `<℮>`).
func isXMLTagStartRune(r rune) bool {
	if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r == ':' {
		return true
	}
	return (r >= 0xC0 && r <= 0xD6) ||
		(r >= 0xD8 && r <= 0xF6) ||
		(r >= 0xF8 && r <= 0x2FF) ||
		(r >= 0x370 && r <= 0x37D) ||
		(r >= 0x37F && r <= 0x1FFF) ||
		(r >= 0x200C && r <= 0x200D) ||
		(r >= 0x2070 && r <= 0x218F) ||
		(r >= 0x2C00 && r <= 0x2FEF) ||
		(r >= 0x3001 && r <= 0xD7FF) ||
		(r >= 0xF900 && r <= 0xFDCF) ||
		(r >= 0xFDF0 && r <= 0xFFFD) ||
		(r >= 0x10000 && r <= 0xEFFFF)
}

// isHTMLTagNameRune matches continuation runes for W3C XML 1.0 NameChar and WHATWG HTML5
// §4.13.3 PCENChar (exact NameStartChar union '-', '.', [0-9], 0xB7, 0x300..0x36F, 0x203F..0x2040).
func isHTMLTagNameRune(r rune) bool {
	return isXMLTagStartRune(r) ||
		(r >= '0' && r <= '9') ||
		r == '-' || r == '.' || r == 0xB7 ||
		(r >= 0x300 && r <= 0x36F) ||
		(r >= 0x203F && r <= 0x2040)
}

func startsWithURLScheme(s string) bool {
	if len(s) < 4 {
		return false
	}
	var buf [8]byte
	n := len(s)
	if n > 8 {
		n = 8
	}
	for i := 0; i < n; i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		buf[i] = c
	}
	low := string(buf[:n])
	return strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "ftp://") || strings.HasPrefix(low, "www.")
}

// matchHTMLTagSpan matches an HTML/XML tag, comment, declaration, processing instruction,
// or truncated opening known HTML tag head starting at text[start] == '<' with bounded
// O(N) DTD state transitions (O(N log N) worst-case via lazy sorted delimiter slices).
// Returns exclusive end byte offset when matched, or 0 if text[start:] is not markup
// (preserving QWERTY layout tokens like "<fyr", "<jkmit", "ОБHF<JNRF" and math like "a<b").
func matchHTMLTagSpan(text string, start int, st *htmlScanState) int {
	n := len(text)
	if start+1 >= n || text[start] != '<' {
		return 0
	}
	p := start + 1

	// 1. HTML comment: <!-- ... --> (unclosed comment runs to EOF per HTML5 §13.2.5.42)
	if p+2 < n && text[p] == '!' && text[p+1] == '-' && text[p+2] == '-' {
		if idx := strings.Index(text[start+4:], "-->"); idx >= 0 {
			return start + 4 + idx + 3
		}
		return n
	}

	// 1b. XML CDATA section: <![CDATA[ ... ]]> (unclosed runs to EOF)
	if start+9 <= n && text[start:start+9] == "<![CDATA[" {
		if idx := strings.Index(text[start+9:], "]]>"); idx >= 0 {
			return start + 9 + idx + 3
		}
		return n
	}

	// 2. Processing instruction: <? ... ?>
	if text[p] == '?' {
		if idx := st.findPIEndAfter(text, start+2); idx >= 0 {
			return idx + 2
		}
		return 0
	}

	// 3. Declaration: <!DOCTYPE ...> including optional XML internal DTD subset [...]
	//    O(N) state transitions (<= 4*N) via state-memoized failed positions (outside /
	//    inBracket / afterBracket) and O(N log N) worst-case total time via lazy sorted
	//    indices for quotes, comments, and processing instructions.
	if text[p] == '!' {
		if p+1 >= n || !((text[p+1] >= 'a' && text[p+1] <= 'z') || (text[p+1] >= 'A' && text[p+1] <= 'Z')) {
			return 0
		}
		if !st.hasGTAfter(text, p+1) {
			return 0
		}
		var stackBuf [32]dtdVisit
		visited := stackBuf[:0]
		fail := func() int {
			if len(visited) > 0 {
				if st.dtdFailed == nil {
					st.dtdFailed = make([]uint8, n)
				}
				for _, v := range visited {
					st.dtdFailed[v.pos] |= v.bit
				}
			}
			return 0
		}
		inBracket := false
		seenBracket := false
		for q := p + 2; q < n; q++ {
			var stateBit uint8
			if inBracket {
				stateBit = dtdFailInBracket
			} else if seenBracket {
				stateBit = dtdFailAfterBracket
			} else {
				stateBit = dtdFailOutside
			}
			if st.dtdFailed != nil && st.dtdFailed[q]&stateBit != 0 {
				return fail()
			}
			st.dtdSteps++
			visited = append(visited, dtdVisit{pos: q, bit: stateBit})

			c := text[q]
			if inBracket {
				if c == ']' {
					inBracket = false
					continue
				}
				if c == '[' {
					return fail()
				}
				if c == '<' && q+3 < n && text[q:q+4] == "<!--" {
					endIdx := st.findCommentEndAfter(text, q+4)
					if endIdx < 0 {
						return fail()
					}
					q = endIdx + 2
					continue
				}
				if c == '<' && q+1 < n && text[q+1] == '?' {
					endIdx := st.findPIEndAfter(text, q+2)
					if endIdx < 0 {
						return fail()
					}
					q = endIdx + 1
					continue
				}
				if c == '"' {
					endIdx := st.findDQuoteAfter(text, q)
					if endIdx < 0 {
						return fail()
					}
					q = endIdx
				} else if c == '\'' {
					endIdx := st.findSQuoteAfter(text, q)
					if endIdx < 0 {
						return fail()
					}
					q = endIdx
				}
				continue
			}
			if seenBracket {
				if c == '>' {
					return q + 1
				}
				if isASCIISpace(c) {
					continue
				}
				return fail()
			}
			if c == '>' {
				return q + 1
			}
			if c == '<' {
				return fail()
			}
			if c == '[' {
				if !st.hasRBracketAfter(text, q) {
					return fail()
				}
				inBracket = true
				seenBracket = true
				continue
			}
			if c == '"' {
				endIdx := st.findDQuoteAfter(text, q)
				if endIdx < 0 {
					return fail()
				}
				q = endIdx
			} else if c == '\'' {
				endIdx := st.findSQuoteAfter(text, q)
				if endIdx < 0 {
					return fail()
				}
				q = endIdx
			}
		}
		return fail()
	}

	// 4. Closing tag: </tagName>
	if text[p] == '/' {
		p++
		if p >= n {
			return 0
		}
		sr, ssz := utf8.DecodeRuneInString(text[p:])
		if !isXMLTagStartRune(sr) {
			return 0
		}
		p += ssz
		for p < n {
			r, sz := utf8.DecodeRuneInString(text[p:])
			if isHTMLTagNameRune(r) {
				p += sz
			} else {
				break
			}
		}
		for p < n && isASCIISpace(text[p]) {
			p++
		}
		if p < n && text[p] == '>' {
			return p + 1
		}
		return 0
	}

	// 5. Opening / self-closing tag: <tagName>, <tagName/>, <tagName attr="val" ...>, or truncated <span
	nameStart := p
	sr, ssz := utf8.DecodeRuneInString(text[p:])
	if !isXMLTagStartRune(sr) {
		return 0
	}
	p += ssz
	for p < n {
		r, sz := utf8.DecodeRuneInString(text[p:])
		if isHTMLTagNameRune(r) {
			p += sz
		} else {
			break
		}
	}
	name := text[nameStart:p]
	_, isKnown := knownHTMLTags[strings.ToLower(name)]

	// Immediate close: <tag> or <tag/> (covers HTML5, SVG, MathML, and uppercase/Unicode XML like <SKU>, <ID>, <ПОЛЕ>)
	if p < n && text[p] == '>' {
		return p + 1
	}
	if p+1 < n && text[p] == '/' && text[p+1] == '>' {
		return p + 2
	}

	// Opening tag with attributes: <tagName attr="val" ...>
	if p < n && isASCIISpace(text[p]) && st.hasGTAfter(text, p) {
		q := p
		hasAttrEq := false
		allBoolStartIdent := true
		for q < n {
			for q < n && isASCIISpace(text[q]) {
				q++
			}
			if q >= n {
				break
			}
			if text[q] == '>' {
				if hasAttrEq || isKnown || strings.IndexByte(name, '-') >= 0 || allBoolStartIdent {
					return q + 1
				}
				break
			}
			if text[q] == '/' && q+1 < n && text[q+1] == '>' {
				return q + 2
			}
			if text[q] == '<' {
				break
			}
			// HTML5 §13.1.2.3 attribute name: any rune except controls, ASCII space, noncharacters,
			// and delimiters '"', '\'', '>', '<', '/', '=' (supports @click, data-имя, NFD, U+00A0).
			ar, asz := utf8.DecodeRuneInString(text[q:])
			if !isHTMLAttrNameRune(ar) {
				break
			}
			attrStartIdent := unicode.IsLetter(ar) || ar == '_' || ar == ':'
			q += asz
			for q < n {
				ar2, asz2 := utf8.DecodeRuneInString(text[q:])
				if isHTMLAttrNameRune(ar2) {
					q += asz2
				} else {
					break
				}
			}
			for q < n && isASCIISpace(text[q]) {
				q++
			}
			if q < n && text[q] == '=' {
				hasAttrEq = true
				q++
				for q < n && isASCIISpace(text[q]) {
					q++
				}
				if q >= n {
					break
				}
				if text[q] == '"' {
					if !st.hasDQuoteAfter(text, q) {
						break
					}
					q++
					for q < n && text[q] != '"' {
						q++
					}
					if q >= n {
						break
					}
					q++
				} else if text[q] == '\'' {
					if !st.hasSQuoteAfter(text, q) {
						break
					}
					q++
					for q < n && text[q] != '\'' {
						q++
					}
					if q >= n {
						break
					}
					q++
				} else {
					// HTML5 unquoted attribute value (allows UTF-8, stops on ASCII space or forbidden delimiters).
					valStart := q
					for q < n {
						vc := text[q]
						if isASCIISpace(vc) || vc == '>' || vc == '<' || vc == '"' || vc == '\'' || vc == '`' {
							break
						}
						q++
					}
					if q == valStart {
						break
					}
				}
			} else if !attrStartIdent {
				allBoolStartIdent = false
			}
		}
	}

	// Truncated opening known HTML tag without '>' (e.g. raw "<span" or "<br" in news headlines)
	if isKnown && len(name) >= 2 && (p == n || isASCIISpace(text[p])) {
		if start == 0 {
			return p
		}
		prevR, _ := utf8.DecodeLastRuneInString(text[:start])
		if !isWordCoreRune(prevR) {
			return p
		}
	}
	return 0
}

// knownHTMLTags contains standard HTML/SVG tag names protected from accidental
// QWERTY '<' -> 'Б' layout conversion when an opening tag is split on whitespace ("<span class=...").
var knownHTMLTags = map[string]struct{}{
	"a": {}, "abbr": {}, "address": {}, "area": {}, "article": {}, "aside": {}, "audio": {},
	"b": {}, "base": {}, "bdi": {}, "bdo": {}, "blockquote": {}, "body": {}, "br": {}, "button": {},
	"canvas": {}, "caption": {}, "cite": {}, "code": {}, "col": {}, "colgroup": {},
	"data": {}, "datalist": {}, "dd": {}, "del": {}, "details": {}, "dfn": {}, "dialog": {}, "div": {}, "dl": {}, "dt": {},
	"em": {}, "embed": {}, "fieldset": {}, "figcaption": {}, "figure": {}, "footer": {}, "form": {},
	"h1": {}, "h2": {}, "h3": {}, "h4": {}, "h5": {}, "h6": {}, "head": {}, "header": {}, "hgroup": {}, "hr": {}, "html": {},
	"i": {}, "iframe": {}, "img": {}, "input": {}, "ins": {}, "kbd": {},
	"label": {}, "legend": {}, "li": {}, "link": {}, "main": {}, "map": {}, "mark": {}, "menu": {}, "meta": {}, "meter": {},
	"nav": {}, "noscript": {}, "object": {}, "ol": {}, "optgroup": {}, "option": {}, "output": {},
	"p": {}, "param": {}, "path": {}, "picture": {}, "pre": {}, "progress": {}, "q": {},
	"rp": {}, "rt": {}, "ruby": {}, "s": {}, "samp": {}, "script": {}, "search": {}, "section": {}, "select": {}, "slot": {},
	"small": {}, "source": {}, "span": {}, "strong": {}, "style": {}, "sub": {}, "summary": {}, "sup": {}, "svg": {},
	"table": {}, "tbody": {}, "td": {}, "template": {}, "textarea": {}, "tfoot": {}, "th": {}, "thead": {},
	"time": {}, "title": {}, "tr": {}, "track": {}, "u": {}, "ul": {}, "var": {}, "video": {}, "wbr": {},
	// Standard W3C SVG 2 & MathML 3 elements embedded in HTML5
	"animate": {}, "animatemotion": {}, "animatetransform": {}, "circle": {}, "clippath": {}, "defs": {}, "desc": {},
	"ellipse": {}, "filter": {}, "foreignobject": {}, "g": {}, "image": {}, "line": {}, "lineargradient": {},
	"marker": {}, "mask": {}, "metadata": {}, "mpath": {}, "pattern": {}, "polygon": {}, "polyline": {},
	"radialgradient": {}, "rect": {}, "set": {}, "stop": {}, "switch": {}, "symbol": {}, "text": {},
	"textpath": {}, "tspan": {}, "use": {}, "view": {},
	"math": {}, "mi": {}, "mn": {}, "mo": {}, "ms": {}, "mtext": {}, "mrow": {}, "mfrac": {}, "msqrt": {},
	"mroot": {}, "msup": {}, "msub": {}, "msubsup": {}, "munder": {}, "mover": {}, "munderover": {},
	"mtable": {}, "mtr": {}, "mtd": {}, "mspace": {}, "mstyle": {}, "annotation": {},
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
