package ruspell

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	symSpellMaxEdit         = 2
	symSpellPrefixLen       = 7
	symSpellMaxBucket       = 16  // top-N highest-frequency words retained per delete bucket (D >= 1)
	symSpellMaxPrefixBucket = 128 // higher cap for exact 7-rune prefix (D == 0): covers long Russian prefixes like "электро-"
)

// unigramModel holds the immutable pointer-free unigram table, prefix SymSpell
// delete-index, 48-bit radix valid-word set (for millions of protected forms),
// and optional pointer-free quantized bigram table.
type unigramModel struct {
	words      *compactWordTable
	deletes    *compactDeleteIndex
	validSet   *compactValidSet
	bigrams    *compactBigramTable
	unigramCnt int
	maxFreq    uint32
}

func (m *unigramModel) isValid(norm string) bool {
	if m == nil || norm == "" {
		return false
	}
	if m.words != nil {
		if id, _, ok := m.words.lookup(norm); ok && id != 0 {
			return true
		}
	}
	return m.validSet != nil && m.validSet.contains(norm)
}

func (m *unigramModel) totalValidCount() int {
	if m == nil {
		return 0
	}
	return m.words.Len() + m.validSet.Len()
}

// buildUnigramModel constructs a deterministic, GC-pointer-free flat-arena SymSpell index
// from word->freq entries and optional valid-only words (used for Zero-Harm protection
// without polluting typo candidates).
func buildUnigramModel(unigrams map[string]uint32, validOnly []string) *unigramModel {
	var validSet *compactValidSet
	if len(validOnly) > 0 {
		// Exclude words already in unigrams so Stats().ValidWords stays exact
		filtered := make([]string, 0, len(validOnly))
		seen := make(map[string]struct{}, len(validOnly))
		for _, raw := range validOnly {
			norm := normalizeKey(raw)
			if norm == "" || len(norm) > 255 {
				continue
			}
			if _, dup := seen[norm]; dup {
				continue
			}
			if _, inUni := unigrams[norm]; inUni {
				continue
			}
			seen[norm] = struct{}{}
			filtered = append(filtered, norm)
		}
		validSet = buildValidSetFromWords(filtered)
	}
	return buildUnigramModelWithValidSet(unigrams, validSet)
}

// buildUnigramModelWithValidSet builds the unigram & SymSpell arenas while attaching
// an existing immutable pointer-free compactValidSet in O(1).
func buildUnigramModelWithValidSet(unigrams map[string]uint32, validSet *compactValidSet) *unigramModel {
	m, _ := buildUnigramModelWithValidSetChecked(unigrams, validSet, defaultModelLoadLimits)
	return m
}

func buildUnigramModelWithValidSetChecked(unigrams map[string]uint32, validSet *compactValidSet, limits modelLoadLimits) (*unigramModel, error) {
	type rawEntry struct {
		word string
		freq uint32
	}

	// Normalize, filter, and deduplicate unigrams first so wordID assignment is 100% deterministic.
	dedup := make(map[string]uint32, len(unigrams))
	for raw, freq := range unigrams {
		norm := normalizeKey(raw)
		if !isPureCyrillicWord(norm) || strings.ContainsRune(norm, '-') || len(norm) > 255 {
			continue
		}
		if freq == 0 {
			freq = 1
		}
		if prev := dedup[norm]; freq > prev {
			dedup[norm] = freq
		}
	}

	sortedUnigrams := make([]rawEntry, 0, len(dedup))
	var maxFreq uint32
	for w, f := range dedup {
		sortedUnigrams = append(sortedUnigrams, rawEntry{word: w, freq: f})
		if f > maxFreq {
			maxFreq = f
		}
	}
	// Deterministic order: frequency DESC, then lexicographical word ASC.
	sort.Slice(sortedUnigrams, func(i, j int) bool {
		if sortedUnigrams[i].freq != sortedUnigrams[j].freq {
			return sortedUnigrams[i].freq > sortedUnigrams[j].freq
		}
		return sortedUnigrams[i].word < sortedUnigrams[j].word
	})

	words := newCompactWordTable(len(sortedUnigrams))
	indexedIDs := make([]uint32, 0, len(sortedUnigrams))
	dh := sha256.New()
	var lb [8]byte
	var fb [4]byte
	for _, item := range sortedUnigrams {
		if id := words.upsert(item.word, item.freq); id != 0 {
			indexedIDs = append(indexedIDs, id)
			binary.LittleEndian.PutUint64(lb[:], uint64(len(item.word)))
			_, _ = dh.Write(lb[:])
			_, _ = io.WriteString(dh, item.word)
			binary.LittleEndian.PutUint32(fb[:], item.freq)
			_, _ = dh.Write(fb[:])
		}
	}
	copy(words.contentDigest[:], dh.Sum(nil))
	words.freeze()

	// Free temporary maps before building delete buckets to reduce peak RSS.
	dedup = nil
	sortedUnigrams = nil

	// First pass: count unique keys and bucket sizes (higher cap for exact prefix hs[0])
	type bucketHead struct {
		count uint16
		cap   uint16
		last  uint32 // last inserted wordID (for fast O(1) dedup within the same word)
	}
	countsHint := len(indexedIDs) * 6
	if limits.maxDeleteIndexBytes > 0 {
		maxHint := limits.maxDeleteIndexBytes / 24
		if maxHint < 16 {
			maxHint = 16
		}
		if countsHint > maxHint {
			countsHint = maxHint
		}
	}
	counts := make(map[uint64]bucketHead, countsHint)
	var scratch []rune
	var delHashes [40]uint64
	totalPostings := 0

	for _, id := range indexedIDs {
		w := words.wordString(id)
		if utf8.RuneCountInString(w) < 3 {
			continue
		}
		hs := collectPrefixDeleteHashes(w, symSpellMaxEdit, symSpellPrefixLen, &scratch, delHashes[:0])
		for hi, h := range hs {
			bh := counts[h]
			lim := uint16(symSpellMaxBucket)
			if hi == 0 {
				lim = symSpellMaxPrefixBucket
			}
			if lim > bh.cap {
				bh.cap = lim
			}
			if bh.count >= bh.cap || bh.last == id {
				counts[h] = bh
				continue
			}
			bh.count++
			bh.last = id
			counts[h] = bh
			totalPostings++
			if limits.maxDeleteIndexBytes > 0 && (uint64(len(counts))*24+uint64(totalPostings)*4) > uint64(limits.maxDeleteIndexBytes) {
				return nil, fmt.Errorf("%w: SymSpell delete index first-pass exceeds limit (%d bytes)",
					ErrModelLimitExceeded, limits.maxDeleteIndexBytes)
			}
		}
	}

	nKeys := len(counts)
	bucketCap := nKeys*10/7 + 16
	if bucketCap < 32 {
		bucketCap = 32
	}
	// Check derived delete-index memory budget BEFORE allocating buckets, postings, and bloom!
	if limits.maxDeleteIndexBytes > 0 {
		minBloomBits := uint64(nKeys) * 10
		if minBloomBits < 1024 {
			minBloomBits = 1024
		}
		bloomBits := uint64(1)
		for bloomBits < minBloomBits {
			bloomBits <<= 1
		}
		estBytes := uint64(bucketCap)*16 + uint64(totalPostings)*4 + bloomBits/8
		if estBytes > uint64(limits.maxDeleteIndexBytes) {
			return nil, fmt.Errorf("%w: derived SymSpell delete index (%d bytes) exceeds limit (%d bytes)",
				ErrModelLimitExceeded, estBytes, limits.maxDeleteIndexBytes)
		}
	}
	bloom := newBloomFilter(nKeys)
	buckets := make([]deleteBucket, bucketCap)
	postings := make([]uint32, totalPostings)
	nBuckets := uint32(bucketCap)

	// Sort keys for deterministic bucket placement
	sortedKeys := make([]uint64, 0, nKeys)
	for h := range counts {
		sortedKeys = append(sortedKeys, h)
	}
	sort.Slice(sortedKeys, func(i, j int) bool { return sortedKeys[i] < sortedKeys[j] })

	// Second pass: write wordIDs directly into flat postings slice (ZERO intermediate []uint32 slices!)
	// Record exact per-bucket allocated limit using next bucket offset or postings cap via bucketCapMap?
	// Even simpler: pre-store each bucket's allocated count in a temporary []uint16 (zero map overhead).
	bucketLimit := make([]uint16, bucketCap)
	var writeOff uint32
	for _, h := range sortedKeys {
		nz := nonZeroHash(h)
		cnt := counts[h].count
		bloom.addHash(nz)

		idx := fastRange(uint32(nz^(nz>>32)), nBuckets)
		for buckets[idx].keyHash != 0 {
			idx++
			if idx == nBuckets {
				idx = 0
			}
		}
		buckets[idx] = deleteBucket{
			keyHash: nz,
			postOff: writeOff,
			postLen: 0, // filled in pass 2 up to bucketLimit[idx]
		}
		bucketLimit[idx] = cnt
		writeOff += uint32(cnt)
	}
	counts = nil
	sortedKeys = nil

	for _, id := range indexedIDs {
		w := words.wordString(id)
		if utf8.RuneCountInString(w) < 3 {
			continue
		}
		hs := collectPrefixDeleteHashes(w, symSpellMaxEdit, symSpellPrefixLen, &scratch, delHashes[:0])
		for _, h := range hs {
			nz := nonZeroHash(h)
			idx := fastRange(uint32(nz^(nz>>32)), nBuckets)
			for buckets[idx].keyHash != nz {
				idx++
				if idx == nBuckets {
					idx = 0
				}
			}
			b := &buckets[idx]
			if b.postLen >= bucketLimit[idx] {
				continue
			}
			if b.postLen > 0 && postings[b.postOff+uint32(b.postLen)-1] == id {
				continue
			}
			postings[b.postOff+uint32(b.postLen)] = id
			b.postLen++
		}
	}
	bucketLimit = nil

	return &unigramModel{
		words:      words,
		deletes:    &compactDeleteIndex{bloom: bloom, buckets: buckets, postings: postings, keys: nKeys},
		validSet:   validSet,
		unigramCnt: len(indexedIDs),
		maxFreq:    maxFreq,
	}, nil
}

// collectPrefixDeleteHashes generates 64-bit hashes of the prefix and all 1..maxEdit
// character deletions of the prefix (Wolf Garbe's prefix-indexed SymSpell).
func collectPrefixDeleteHashes(word string, maxEdit, prefixLen int, rBuf *[]rune, out []uint64) []uint64 {
	rs := (*rBuf)[:0]
	for _, r := range word {
		rs = append(rs, r)
		if len(rs) == prefixLen {
			break
		}
	}
	*rBuf = rs
	n := len(rs)
	if n == 0 {
		return out
	}

	var bBuf [64]byte
	hashRunes := func(slice []rune) uint64 {
		b := bBuf[:0]
		for _, r := range slice {
			b = utf8.AppendRune(b, r)
		}
		return nonZeroHash(hashBytes(b))
	}

	// Distance 0 (prefix itself)
	out = append(out, hashRunes(rs))
	if maxEdit < 1 || n <= 2 {
		return out
	}

	// Distance 1 deletions
	var tmp1 [16]rune
	for i := 0; i < n; i++ {
		k := 0
		for p := 0; p < n; p++ {
			if p != i {
				tmp1[k] = rs[p]
				k++
			}
		}
		out = append(out, hashRunes(tmp1[:k]))

		// Distance 2 deletions (j > i avoids duplicate unordered pairs)
		if maxEdit >= 2 && n >= 4 {
			var tmp2 [16]rune
			for j := i + 1; j < n; j++ {
				m := 0
				for p := 0; p < n; p++ {
					if p != i && p != j {
						tmp2[m] = rs[p]
						m++
					}
				}
				out = append(out, hashRunes(tmp2[:m]))
			}
		}
	}
	return out
}

// suggestTypo queries the flat-arena SymSpell index without neighbor context.
func (m *unigramModel) suggestTypo(word string, opts Options) ([]Candidate, float64, bool) {
	return m.suggestTypoWithContext(word, "", "", opts)
}

// suggestTypoWithContext queries the flat-arena SymSpell index and ranks candidates via Noisy Channel:
//
//	score(w) = log10(freq(w) + 1) - lambda * WeightedEditCost(query, w) + bigramContextBonus(prev, w, next)
//
// Returns (candidates, confidence, tied). Known valid words are preserved here (contextual
// real-word disambiguation is handled separately by suggestRealWordContext). Confidence is
// computed before MaxCandidates truncation so output limits never alter scoring decisions.
func (m *unigramModel) suggestTypoWithContext(word, prevCtx, nextCtx string, opts Options) ([]Candidate, float64, bool) {
	if m == nil || m.words == nil || m.deletes == nil || m.unigramCnt == 0 {
		return nil, 0, false
	}
	q := normalizeKey(word)
	if len(q) > 128 || !isPureCyrillicWord(q) || strings.ContainsRune(q, '-') {
		return nil, 0, false
	}
	qRunes := []rune(q)
	qLen := len(qRunes)
	if qLen < 3 || qLen > 64 {
		return nil, 0, false
	}

	// Known valid word (in unigrams OR 3M+ validSet): never alter in OOV typo search.
	if m.isValid(q) {
		return nil, 0, false
	}

	// Zero-Harm guard: short (3..4 rune) Cyrillic tokens with ZERO Russian vowels
	// (e.g. "пвх", "бкд", "кмк", "дсп", "мдф", "гбц", "грм", "птф", "смб", "чпу")
	// are overwhelmingly technical abbreviations/acronyms rather than typos of common words.
	if qLen <= 4 && !hasRussianVowel(qRunes) {
		return nil, 0, false
	}

	// Fast expressive repeat-letter collapse ("каааак" -> "как", "привееет" -> "привет").
	// Only fires when 3+ identical consecutive runes appear AND the collapsed word is in unigrams.
	if hasTripleRun(qRunes) {
		if cands, conf, tied := m.suggestCollapsedRepeats(qRunes, opts); len(cands) > 0 {
			return cands, conf, tied
		}
	}

	// Zero-Harm edit budget: short words (3..4 runes) allow at most raw edit distance 1
	maxRawEdit := 2
	if qLen <= 4 {
		maxRawEdit = 1
	}

	var scratch []rune
	var delHashes [40]uint64
	hashes := collectPrefixDeleteHashes(q, maxRawEdit, symSpellPrefixLen, &scratch, delHashes[:0])

	seen := make(map[uint32]struct{}, 32)
	var cands []Candidate

	lambda := 3.8
	if opts.Profile == ProfileBalanced {
		lambda = 3.2
	}

	useCtx := !opts.DisableBigrams && !opts.ByWords && m.bigrams != nil && (prevCtx != "" || nextCtx != "")

	// Length-scaled Zero-Harm cost budgets for rawD=1 vs rawD=2:
	// Short words tolerate only high-probability phonetic/keyboard/double edits;
	// longer words (>= 7 runes) allow 1 distant substitution ("аккамулятор"->"аккумулятор")
	// and 2 low-cost edits ("синхрафазатрон" cost 1.10, "караввай" cost 1.05).
	var maxCostD1, maxCostD2 float64
	if opts.Profile == ProfileBalanced {
		switch {
		case qLen == 3:
			maxCostD1, maxCostD2 = 0.70, 0.70
		case qLen == 4:
			maxCostD1, maxCostD2 = 0.95, 0.95
		case qLen == 5:
			maxCostD1, maxCostD2 = 1.15, 1.15
		default:
			maxCostD1, maxCostD2 = 1.35, 1.45
		}
	} else {
		switch {
		case qLen == 3:
			maxCostD1, maxCostD2 = 0.65, 0.65
		case qLen == 4:
			maxCostD1, maxCostD2 = 0.85, 0.85
		case qLen == 5:
			maxCostD1, maxCostD2 = 1.00, 0.95
		case qLen == 6:
			maxCostD1, maxCostD2 = 1.10, 1.00
		default:
			maxCostD1, maxCostD2 = 1.25, 1.25
		}
	}

	for _, h := range hashes {
		ids := m.deletes.lookup(h)
		for _, id := range ids {
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			candWord := m.words.wordString(id)
			if candWord == q {
				continue
			}
			cRunes := []rune(candWord)
			rawD := rawEditDistanceLE(qRunes, cRunes, maxRawEdit)
			if rawD > maxRawEdit {
				continue
			}
			cost := WeightedEditCost(q, candWord)
			costLimit := maxCostD1
			if rawD >= 2 {
				costLimit = maxCostD2
			}
			if cost > costLimit {
				continue
			}
			freq := m.words.freq(id)
			if opts.Profile == ProfileSafe && qLen == 3 && m.maxFreq >= 100 && freq < 10 {
				continue
			}
			score := math.Log10(float64(freq)+1.0) - lambda*cost
			if useCtx {
				score += m.bigramContextBonus(prevCtx, candWord, nextCtx, freq)
			}
			cands = append(cands, Candidate{
				Word:  candWord,
				Cost:  cost,
				Score: math.Round(score*1000) / 1000,
				Freq:  freq,
			})
		}
	}

	if len(cands) == 0 {
		return nil, 0, false
	}

	// Full deterministic ordering: Score DESC -> Cost ASC -> Freq DESC -> Word ASC
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].Score != cands[j].Score {
			return cands[i].Score > cands[j].Score
		}
		if cands[i].Cost != cands[j].Cost {
			return cands[i].Cost < cands[j].Cost
		}
		if cands[i].Freq != cands[j].Freq {
			return cands[i].Freq > cands[j].Freq
		}
		return cands[i].Word < cands[j].Word
	})

	// Compute confidence and tie status BEFORE applying MaxCandidates truncation!
	top := cands[0]
	tied := len(cands) > 1 &&
		top.Score == cands[1].Score &&
		top.Cost == cands[1].Cost &&
		top.Freq == cands[1].Freq

	conf := 0.96 - 0.18*top.Cost
	if len(cands) > 1 {
		margin := top.Score - cands[1].Score
		if tied {
			conf = 0.50
		} else if margin < 0.35 {
			conf -= 0.08
		} else if margin > 1.2 {
			conf += 0.03
		}
	}
	if conf > 0.99 {
		conf = 0.99
	}
	if conf < 0.50 {
		conf = 0.50
	}

	limit := opts.maxCandidates()
	if len(cands) > limit {
		cands = cands[:limit]
	}

	return cands, math.Round(conf*100) / 100, tied
}

func hasTripleRun(rs []rune) bool {
	for i := 2; i < len(rs); i++ {
		if rs[i] == rs[i-1] && rs[i] == rs[i-2] {
			return true
		}
	}
	return false
}

func squeezeRuns(rs []rune, maxRun int) string {
	out := make([]rune, 0, len(rs))
	run := 0
	var prev rune
	for _, r := range rs {
		if r == prev {
			run++
			if run <= maxRun {
				out = append(out, r)
			}
		} else {
			prev = r
			run = 1
			out = append(out, r)
		}
	}
	return string(out)
}

func (m *unigramModel) suggestCollapsedRepeats(qRunes []rune, opts Options) ([]Candidate, float64, bool) {
	c1 := squeezeRuns(qRunes, 1)
	c2 := squeezeRuns(qRunes, 2)
	var cands []Candidate
	seen := make(map[string]struct{}, 2)
	for _, cand := range []string{c2, c1} {
		if _, dup := seen[cand]; dup {
			continue
		}
		seen[cand] = struct{}{}
		if id, freq, ok := m.words.lookup(cand); ok && id != 0 && freq > 0 {
			score := math.Log10(float64(freq)+1.0) - 1.5
			cands = append(cands, Candidate{
				Word:  cand,
				Cost:  0.45,
				Score: math.Round(score*1000) / 1000,
				Freq:  freq,
			})
		}
	}
	if len(cands) == 0 {
		return nil, 0, false
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].Freq != cands[j].Freq {
			return cands[i].Freq > cands[j].Freq
		}
		return cands[i].Word < cands[j].Word
	})
	limit := opts.maxCandidates()
	if len(cands) > limit {
		cands = cands[:limit]
	}
	return cands, 0.92, false
}

// parseUnigramsTSV parses a plain or gzipped TSV of "word<TAB>freq" (or single-column word list)
// with UTF-8 validation, strict frequency parsing, and resource budgets.
func parseUnigramsTSV(data []byte, maxEntries int, limits modelLoadLimits) (map[string]uint32, int, error) {
	if maxEntries <= 0 || maxEntries > limits.maxUnigramEntries {
		maxEntries = limits.maxUnigramEntries
	}
	r, closer, err := limitedDecompressReader(data, limits)
	if err != nil {
		return nil, 0, err
	}
	defer closer()

	out := make(map[string]uint32, 4096)
	rawLines := 0
	lineNo := 0
	arenaBytes := 0
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		lineNo++
		rawBytes := sc.Bytes()
		if !utf8.Valid(rawBytes) {
			return nil, 0, fmt.Errorf("ruspell: unigrams line %d contains invalid UTF-8", lineNo)
		}
		line := strings.TrimSpace(string(rawBytes))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		word, rest, hasTab := strings.Cut(line, "\t")
		word = strings.TrimSpace(word)
		if word == "" {
			return nil, 0, fmt.Errorf("ruspell: unigrams line %d has empty word", lineNo)
		}
		if rawLines >= maxEntries {
			return nil, 0, fmt.Errorf("%w: unigrams entry count exceeds limit %d", ErrModelLimitExceeded, maxEntries)
		}
		rawLines++
		var freq uint32 = 1
		if hasTab {
			fStr, _, _ := strings.Cut(strings.TrimSpace(rest), "\t")
			if fStr == "" {
				return nil, 0, fmt.Errorf("ruspell: unigrams line %d missing frequency", lineNo)
			}
			v, err := strconv.ParseUint(fStr, 10, 32)
			if err != nil || v == 0 {
				return nil, 0, fmt.Errorf("ruspell: unigrams line %d invalid frequency %q", lineNo, fStr)
			}
			freq = uint32(v)
		}
		norm := normalizeKey(word)
		if len(norm) == 0 || len(norm) > maxModelWordBytes {
			return nil, 0, fmt.Errorf("ruspell: unigrams line %d word length %d exceeds max %d", lineNo, len(norm), maxModelWordBytes)
		}
		if !isPureCyrillicWord(norm) || strings.ContainsRune(norm, '-') {
			// Skip non-indexable tokens here so len(out) matches exact active unigram count
			continue
		}
		if prev, exists := out[norm]; !exists {
			arenaBytes += len(norm)
			if arenaBytes > limits.maxArenaBytes {
				return nil, 0, fmt.Errorf("%w: unigrams arena size exceeds %d bytes", ErrModelLimitExceeded, limits.maxArenaBytes)
			}
			out[norm] = freq
		} else if freq > prev {
			out[norm] = freq
		}
	}
	if err := sc.Err(); err != nil {
		return nil, 0, err
	}
	return out, rawLines, nil
}

// parseWordList parses a plain or gzipped line- or TSV-formatted list (uses column 0) with resource budgets.
func parseWordList(data []byte, maxEntries int, limits modelLoadLimits) ([]string, error) {
	if maxEntries <= 0 || maxEntries > limits.maxListEntries {
		maxEntries = limits.maxListEntries
	}
	r, closer, err := limitedDecompressReader(data, limits)
	if err != nil {
		return nil, err
	}
	defer closer()

	var words []string
	lineNo := 0
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		lineNo++
		rawBytes := sc.Bytes()
		if !utf8.Valid(rawBytes) {
			return nil, fmt.Errorf("ruspell: word list line %d contains invalid UTF-8", lineNo)
		}
		line := strings.TrimSpace(string(rawBytes))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		col0, _, _ := strings.Cut(line, "\t")
		col0 = strings.TrimSpace(col0)
		if col0 != "" {
			if len(words) >= maxEntries {
				return nil, fmt.Errorf("%w: word list exceeds limit %d", ErrModelLimitExceeded, maxEntries)
			}
			words = append(words, col0)
		}
	}
	return words, sc.Err()
}

// parseOverridesTSV parses "wrong<TAB>right" override lines with resource budgets.
func parseOverridesTSV(data []byte, maxEntries int, limits modelLoadLimits) (map[string]string, error) {
	if maxEntries <= 0 || maxEntries > limits.maxListEntries {
		maxEntries = limits.maxListEntries
	}
	r, closer, err := limitedDecompressReader(data, limits)
	if err != nil {
		return nil, err
	}
	defer closer()

	out := make(map[string]string)
	lineNo := 0
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		lineNo++
		rawBytes := sc.Bytes()
		if !utf8.Valid(rawBytes) {
			return nil, fmt.Errorf("ruspell: overrides line %d contains invalid UTF-8", lineNo)
		}
		line := strings.TrimSpace(string(rawBytes))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "\t")
		if !ok {
			return nil, fmt.Errorf("ruspell: overrides line %d missing TAB separator", lineNo)
		}
		k = normalizeKey(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			if len(out) >= maxEntries {
				return nil, fmt.Errorf("%w: overrides exceeds limit %d", ErrModelLimitExceeded, maxEntries)
			}
			out[k] = v
		}
	}
	return out, sc.Err()
}

func maybeGunzip(data []byte) (io.Reader, func(), error) {
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, func() {}, err
		}
		return gz, func() { _ = gz.Close() }, nil
	}
	return bytes.NewReader(data), func() {}, nil
}
