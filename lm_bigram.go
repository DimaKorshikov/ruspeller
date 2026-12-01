package ruspell

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/maphash"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const bigramNumToken = "<num>"

// hashBigramPair computes a 64-bit hash for an ordered word pair (w1, w2) with zero heap allocations.
// The NUL separator prevents ambiguity between ("ab","c") and ("a","bc").
func hashBigramPair(w1, w2 string) uint64 {
	var h maphash.Hash
	h.SetSeed(arenaHashSeed)
	_, _ = h.WriteString(w1)
	_ = h.WriteByte(0)
	_, _ = h.WriteString(w2)
	return h.Sum64()
}

func hashBigramBytes(w1, w2 []byte) uint64 {
	var h maphash.Hash
	h.SetSeed(arenaHashSeed)
	_, _ = h.Write(w1)
	_ = h.WriteByte(0)
	_, _ = h.Write(w2)
	return h.Sum64()
}

// compactBigramTable stores quantized written-Russian word-pair frequencies in flat,
// GC-pointer-free slices (5 bytes per quantized bigram: 4-byte suffix + 1-byte tier).
//
// Effective key width is 48 bits (16-bit radix bucket + 32-bit sorted suffix), giving a
// theoretical false-collision probability of ~N / 2^48 (~1.8e-9 for 500,000 bigrams) and
// O(log(N/65536)) ~= 4 cache-local comparisons per lookup with zero heap allocations.
type compactBigramTable struct {
	offsets       [65537]uint32 // bucket boundaries indexed by top 16 bits of 64-bit hash
	keys          []uint32      // lower 32 bits of hash, sorted ascending within each bucket
	tiers         []uint8       // 1-based index into freqTable (when <= 255 distinct frequencies)
	freqTable     []uint32      // sorted unique quantized frequency tiers (1-based: index 0 unused)
	freqs         []uint32      // exact fallback frequencies when a custom file has > 255 distinct values
	totalFreq     uint64
	count         int
	contentDigest [32]byte // deterministic SHA-256 over canonical sorted (w1, w2, maxFreq) entries
}

// Len returns the exact number of unique bigrams stored in the table.
func (b *compactBigramTable) Len() int {
	if b == nil {
		return 0
	}
	return b.count
}

// freq returns the stored frequency of (w1, w2), or 0 if absent. Zero heap allocations.
func (b *compactBigramTable) freq(w1, w2 string) uint32 {
	if b == nil || b.count == 0 || w1 == "" || w2 == "" {
		return 0
	}
	h := hashBigramPair(w1, w2)
	bucket := h >> 48
	target := uint32(h)
	lo := b.offsets[bucket]
	hi := b.offsets[bucket+1]
	for lo < hi {
		mid := lo + (hi-lo)/2
		val := b.keys[mid]
		if val < target {
			lo = mid + 1
		} else if val > target {
			hi = mid
		} else {
			if len(b.tiers) > 0 {
				return b.freqTable[b.tiers[mid]]
			}
			return b.freqs[mid]
		}
	}
	return 0
}

// normalizeContextToken converts a token to its bigram lookup key:
// pure numbers map to "<num>", pure Cyrillic words (including single-letter prepositions/conjunctions)
// normalize via lower + ё->е, and all other tokens return "".
func normalizeContextToken(tok string) string {
	if tok == "" {
		return ""
	}
	if isNumericContextToken(tok) {
		return bigramNumToken
	}
	if !isPureCyrillicWord(tok) || strings.ContainsRune(tok, '-') {
		return ""
	}
	return normalizeKey(tok)
}

func isNumericContextToken(s string) bool {
	hasDigit := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			hasDigit = true
			continue
		}
		if (c == '.' || c == ',') && i > 0 && i+1 < len(s) {
			continue
		}
		return false
	}
	return hasDigit
}

func isSingleLetterRUFunctionWord(w string) bool {
	switch w {
	case "в", "с", "к", "о", "у", "и", "а", "я":
		return true
	}
	return false
}

func isSingleLetterRUSplitParticle(w string) bool {
	switch w {
	case "б", "ж":
		return true
	}
	return false
}

// streamBigramRows decodes plain or gzipped "w1<TAB>w2<TAB>freq" TSV with strict UTF-8,
// column, NUL-byte, length, and resource-budget checks, reporting whether normalized
// pairs are strictly ascending in (w1, \x00, w2) UTF-8 byte order.
func streamBigramRows(
	data []byte,
	maxEntries int,
	limits modelLoadLimits,
	fn func(h uint64, w1, w2 []byte, freq uint32),
) (int, bool, error) {
	r, closer, err := limitedDecompressReader(data, limits)
	if err != nil {
		return 0, false, err
	}
	defer closer()

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var prevOrderBuf [maxModelWordBytes*2 + 2]byte
	prevOrderLen := 0
	var curOrderBuf [maxModelWordBytes*2 + 2]byte
	var w1Buf [maxModelWordBytes + 8]byte
	var w2Buf [maxModelWordBytes + 8]byte

	strictlySorted := true
	count := 0
	lineNo := 0

	normBigramCol := func(raw []byte, dst []byte) ([]byte, error) {
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			return nil, fmt.Errorf("empty token")
		}
		if bytes.IndexByte(raw, 0) >= 0 {
			return nil, fmt.Errorf("embedded NUL byte")
		}
		if bytes.Equal(raw, []byte(bigramNumToken)) {
			return append(dst[:0], bigramNumToken...), nil
		}
		needsNorm := false
		for i := 0; i < len(raw); i++ {
			c := raw[i]
			if (c >= 'A' && c <= 'Z') || c == 0xd0 || c == 0xd1 {
				needsNorm = true
				break
			}
		}
		if needsNorm {
			s := normalizeKey(string(raw))
			if len(s) == 0 || len(s) > maxModelWordBytes {
				return nil, fmt.Errorf("word length %d out of range", len(s))
			}
			return append(dst[:0], s...), nil
		}
		if len(raw) > maxModelWordBytes {
			return nil, fmt.Errorf("word length %d out of range", len(raw))
		}
		return append(dst[:0], raw...), nil
	}

	for sc.Scan() {
		lineNo++
		line := sc.Bytes()
		for len(line) > 0 && (line[len(line)-1] == '\r' || line[len(line)-1] == ' ') {
			line = line[:len(line)-1]
		}
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		if !utf8.Valid(line) {
			return 0, false, fmt.Errorf("ruspell: bigrams line %d contains invalid UTF-8", lineNo)
		}

		t1 := bytes.IndexByte(line, '\t')
		if t1 <= 0 {
			return 0, false, fmt.Errorf("ruspell: bigrams line %d missing first TAB", lineNo)
		}
		rest := line[t1+1:]
		t2 := bytes.IndexByte(rest, '\t')
		if t2 <= 0 {
			return 0, false, fmt.Errorf("ruspell: bigrams line %d missing second TAB", lineNo)
		}
		rawFreqCol := rest[t2+1:]
		if bytes.IndexByte(rawFreqCol, '\t') >= 0 {
			return 0, false, fmt.Errorf("ruspell: bigrams line %d invalid column count", lineNo)
		}
		freqBytes := bytes.TrimSpace(rawFreqCol)
		if len(freqBytes) == 0 {
			return 0, false, fmt.Errorf("ruspell: bigrams line %d invalid column count", lineNo)
		}
		fVal, err := strconv.ParseUint(string(freqBytes), 10, 32)
		if err != nil || fVal == 0 {
			return 0, false, fmt.Errorf("ruspell: bigrams line %d invalid frequency %q", lineNo, string(freqBytes))
		}

		w1, err := normBigramCol(line[:t1], w1Buf[:0])
		if err != nil {
			return 0, false, fmt.Errorf("ruspell: bigrams line %d column 1: %w", lineNo, err)
		}
		w2, err := normBigramCol(rest[:t2], w2Buf[:0])
		if err != nil {
			return 0, false, fmt.Errorf("ruspell: bigrams line %d column 2: %w", lineNo, err)
		}

		if maxEntries > 0 && count >= maxEntries {
			return 0, false, fmt.Errorf("%w: bigrams entry count exceeds limit %d", ErrModelLimitExceeded, maxEntries)
		}

		if strictlySorted {
			curLen := copy(curOrderBuf[:], w1)
			curOrderBuf[curLen] = 0
			curLen++
			curLen += copy(curOrderBuf[curLen:], w2)
			if count > 0 && bytes.Compare(curOrderBuf[:curLen], prevOrderBuf[:prevOrderLen]) <= 0 {
				strictlySorted = false
			} else {
				prevOrderLen = copy(prevOrderBuf[:], curOrderBuf[:curLen])
			}
		}

		fn(hashBigramBytes(w1, w2), w1, w2, uint32(fVal))
		count++
	}
	if err := sc.Err(); err != nil {
		return 0, false, err
	}
	return count, strictlySorted, nil
}

// parseBigramTable builds a pointer-free compactBigramTable from plain or gzipped TSV
// in two streaming passes with strict memory budgets and exact collision-free uniqueness counting.
// Returns (table, rawEntryCount, exactUniqueCount, err).
func parseBigramTable(data []byte, maxEntries int, limits modelLoadLimits) (*compactBigramTable, int, int, error) {
	if maxEntries <= 0 || maxEntries > limits.maxBigramEntries {
		maxEntries = limits.maxBigramEntries
	}

	var counts [65536]uint32
	distinctFreqs := make(map[uint32]struct{}, 64)
	useTiers := true
	total, strictlySorted, err := streamBigramRows(data, maxEntries, limits, func(h uint64, _, _ []byte, freq uint32) {
		counts[h>>48]++
		if useTiers {
			if _, ok := distinctFreqs[freq]; !ok {
				if len(distinctFreqs) >= 255 {
					useTiers = false
					distinctFreqs = nil
				} else {
					distinctFreqs[freq] = struct{}{}
				}
			}
		}
	})
	if err != nil {
		return nil, 0, 0, err
	}
	if total == 0 {
		return nil, 0, 0, nil
	}
	if total > math.MaxInt32 {
		return nil, 0, 0, fmt.Errorf("%w: bigrams count %d exceeds int32", ErrModelLimitExceeded, total)
	}

	bytesPerEntry := uint64(5)
	if !useTiers {
		bytesPerEntry = 8
	}
	estBytes := uint64(len(counts)+1)*4 + uint64(total)*bytesPerEntry
	if limits.maxBigramIndexBytes > 0 && estBytes > uint64(limits.maxBigramIndexBytes) {
		return nil, 0, 0, fmt.Errorf("%w: bigram table (%d bytes) exceeds limit (%d bytes)",
			ErrModelLimitExceeded, estBytes, limits.maxBigramIndexBytes)
	}

	bt := &compactBigramTable{count: total}
	var off uint64
	for b := 0; b < 65536; b++ {
		bt.offsets[b] = uint32(off)
		off += uint64(counts[b])
		if off > math.MaxUint32 {
			return nil, 0, 0, fmt.Errorf("%w: bigrams offset overflow", ErrModelLimitExceeded)
		}
	}
	bt.offsets[65536] = uint32(off)
	bt.keys = make([]uint32, total)

	var freqToTier map[uint32]uint8
	if useTiers {
		sortedFreqs := make([]uint32, 0, len(distinctFreqs))
		for f := range distinctFreqs {
			sortedFreqs = append(sortedFreqs, f)
		}
		sort.Slice(sortedFreqs, func(i, j int) bool { return sortedFreqs[i] < sortedFreqs[j] })
		bt.freqTable = make([]uint32, len(sortedFreqs)+1)
		freqToTier = make(map[uint32]uint8, len(sortedFreqs))
		for i, f := range sortedFreqs {
			tier := uint8(i + 1)
			bt.freqTable[tier] = f
			freqToTier[f] = tier
		}
		bt.tiers = make([]uint8, total)
	} else {
		bt.freqs = make([]uint32, total)
	}

	var cursor [65536]uint32
	copy(cursor[:], bt.offsets[:65536])

	var exactSeen map[string]uint32
	exactSeenBytes := 0
	var exactLimitErr error
	sortedHash := sha256.New()
	var streamLB [8]byte
	var streamFB [4]byte
	if !strictlySorted {
		exactSeen = make(map[string]uint32, min(total, 65536))
	}

	pass2Total, _, err := streamBigramRows(data, maxEntries, limits, func(h uint64, w1, w2 []byte, freq uint32) {
		b := h >> 48
		pos := cursor[b]
		bt.keys[pos] = uint32(h)
		if useTiers {
			bt.tiers[pos] = freqToTier[freq]
		} else {
			bt.freqs[pos] = freq
		}
		cursor[b] = pos + 1

		if strictlySorted {
			binary.LittleEndian.PutUint64(streamLB[:], uint64(len(w1)))
			_, _ = sortedHash.Write(streamLB[:])
			_, _ = sortedHash.Write(w1)
			binary.LittleEndian.PutUint64(streamLB[:], uint64(len(w2)))
			_, _ = sortedHash.Write(streamLB[:])
			_, _ = sortedHash.Write(w2)
			binary.LittleEndian.PutUint32(streamFB[:], freq)
			_, _ = sortedHash.Write(streamFB[:])
		} else if exactSeen != nil && exactLimitErr == nil {
			keyStr := string(w1) + "\x00" + string(w2)
			if prev, ok := exactSeen[keyStr]; !ok {
				exactSeenBytes += len(keyStr)
				if limits.maxArenaBytes > 0 && exactSeenBytes > limits.maxArenaBytes {
					exactLimitErr = fmt.Errorf("%w: unsorted bigrams deduplication exceeds arena limit %d",
						ErrModelLimitExceeded, limits.maxArenaBytes)
					return
				}
				exactSeen[keyStr] = freq
			} else if freq > prev {
				exactSeen[keyStr] = freq
			}
		}
	})
	if err != nil {
		return nil, 0, 0, err
	}
	if exactLimitErr != nil {
		return nil, 0, 0, exactLimitErr
	}
	if pass2Total != total {
		return nil, 0, 0, fmt.Errorf("ruspell: inconsistent bigrams pass counts (%d vs %d)", total, pass2Total)
	}

	sortAndDedupBigramBuckets(bt)
	exactUnique := total
	if exactSeen != nil {
		exactUnique = len(exactSeen)
		sortedKeys := make([]string, 0, len(exactSeen))
		for k := range exactSeen {
			sortedKeys = append(sortedKeys, k)
		}
		sort.Strings(sortedKeys)
		dh := sha256.New()
		var lb [8]byte
		var fb [4]byte
		for _, k := range sortedKeys {
			sep := strings.IndexByte(k, 0)
			w1 := k[:sep]
			w2 := k[sep+1:]
			binary.LittleEndian.PutUint64(lb[:], uint64(len(w1)))
			_, _ = dh.Write(lb[:])
			_, _ = io.WriteString(dh, w1)
			binary.LittleEndian.PutUint64(lb[:], uint64(len(w2)))
			_, _ = dh.Write(lb[:])
			_, _ = io.WriteString(dh, w2)
			binary.LittleEndian.PutUint32(fb[:], exactSeen[k])
			_, _ = dh.Write(fb[:])
		}
		copy(bt.contentDigest[:], dh.Sum(nil))
	} else {
		copy(bt.contentDigest[:], sortedHash.Sum(nil))
	}
	bt.count = exactUnique
	return bt, total, exactUnique, nil
}

func sortAndDedupBigramBuckets(bt *compactBigramTable) {
	keys := bt.keys
	useTiers := len(bt.tiers) > 0
	write := uint32(0)
	var totalFreq uint64

	for b := 0; b < 65536; b++ {
		start := bt.offsets[b]
		end := bt.offsets[b+1]
		// Insertion sort on small L1-resident buckets (~8 elements for 500k bigrams)
		for i := start + 1; i < end; i++ {
			k := keys[i]
			if useTiers {
				t := bt.tiers[i]
				j := i
				for j > start && keys[j-1] > k {
					keys[j] = keys[j-1]
					bt.tiers[j] = bt.tiers[j-1]
					j--
				}
				keys[j] = k
				bt.tiers[j] = t
			} else {
				f := bt.freqs[i]
				j := i
				for j > start && keys[j-1] > k {
					keys[j] = keys[j-1]
					bt.freqs[j] = bt.freqs[j-1]
					j--
				}
				keys[j] = k
				bt.freqs[j] = f
			}
		}
		bt.offsets[b] = write
		for i := start; i < end; i++ {
			if i > start && keys[i] == keys[write-1] {
				// Keep the highest frequency on duplicate key
				if useTiers {
					if bt.tiers[i] > bt.tiers[write-1] {
						totalFreq -= uint64(bt.freqTable[bt.tiers[write-1]])
						bt.tiers[write-1] = bt.tiers[i]
						totalFreq += uint64(bt.freqTable[bt.tiers[write-1]])
					}
				} else if bt.freqs[i] > bt.freqs[write-1] {
					totalFreq -= uint64(bt.freqs[write-1])
					bt.freqs[write-1] = bt.freqs[i]
					totalFreq += uint64(bt.freqs[write-1])
				}
				continue
			}
			keys[write] = keys[i]
			if useTiers {
				bt.tiers[write] = bt.tiers[i]
				totalFreq += uint64(bt.freqTable[bt.tiers[write]])
			} else {
				bt.freqs[write] = bt.freqs[i]
				totalFreq += uint64(bt.freqs[write])
			}
			write++
		}
	}
	bt.offsets[65536] = write
	bt.keys = keys[:write]
	if useTiers {
		bt.tiers = bt.tiers[:write]
	} else {
		bt.freqs = bt.freqs[:write]
	}
	bt.totalFreq = totalFreq
	bt.count = int(write)
}

// buildBigramTableFromMap constructs a compactBigramTable directly from an in-memory map
// of "w1 w2" or "w1\tw2" -> freq (handy for tests and programmatic initialization).
func buildBigramTableFromMap(pairs map[string]uint32) *compactBigramTable {
	if len(pairs) == 0 {
		return nil
	}
	var buf bytes.Buffer
	for k, f := range pairs {
		if f == 0 {
			continue
		}
		w1, w2, ok := strings.Cut(k, "\t")
		if !ok {
			w1, w2, ok = strings.Cut(k, " ")
		}
		if !ok || w1 == "" || w2 == "" {
			continue
		}
		buf.WriteString(w1)
		buf.WriteByte('\t')
		buf.WriteString(w2)
		buf.WriteByte('\t')
		buf.WriteString(strconv.FormatUint(uint64(f), 10))
		buf.WriteByte('\n')
	}
	bt, _, _, err := parseBigramTable(buf.Bytes(), defaultModelLoadLimits.maxBigramEntries, defaultModelLoadLimits)
	if err != nil {
		return nil
	}
	return bt
}

// unigramPriorFreq returns an approximate unigram frequency for normalization in Stupid Backoff,
// handling single-letter Russian function words and "<num>" that are intentionally excluded from SymSpell unigrams.
func (m *unigramModel) unigramPriorFreq(w string) float64 {
	if m == nil || w == "" {
		return 10.0
	}
	if m.words != nil {
		if id, f, ok := m.words.lookup(w); ok && id != 0 && f > 0 {
			return float64(f)
		}
	}
	scale := float64(m.maxFreq)
	if scale < 1000 {
		scale = 1000
	}
	switch w {
	case "в", "и", bigramNumToken:
		return scale * 1.2
	case "с", "к", "о", "у", "а", "я":
		return scale * 0.45
	default:
		return 5.0
	}
}

// bigramContextBonus computes a bounded Stupid-Backoff contextual log10 bonus for candidate
// word `cand` given immediate left/right tokens within the same punctuation-free span.
// Returns 0 when neither side has bigram evidence so unigram-only behavior is untouched.
func (m *unigramModel) bigramContextBonus(prevCtx, cand, nextCtx string, candFreq uint32) float64 {
	if m == nil || m.bigrams == nil || m.bigrams.count == 0 {
		return 0
	}
	// Total corpus mass for backoff probability P(w) = C(w) / N
	nMass := float64(m.bigrams.totalFreq)
	if nMass < 10000 {
		nMass = float64(m.maxFreq) * 40.0
		if nMass < 10000 {
			nMass = 10000
		}
	}
	cf := float64(candFreq)
	if cf < 1 {
		cf = 1
	}

	const backoffAlpha = 0.4
	var bonus float64

	if prevCtx != "" {
		if bf := m.bigrams.freq(prevCtx, cand); bf > 0 {
			pCond := float64(bf) / (m.unigramPriorFreq(prevCtx) + 10.0)
			pBack := backoffAlpha * cf / nMass
			if pBack < 1e-12 {
				pBack = 1e-12
			}
			// Combine conditional lift (Stupid Backoff vs unigram prior) and log-frequency evidence
			lift := math.Log10(pCond / pBack)
			if lift < 0.20 {
				lift = 0.20
			}
			if lift > 2.6 {
				lift = 2.6
			}
			bonus += 0.65*lift + 0.25*math.Log10(float64(bf)+1.0)
		}
	}

	if nextCtx != "" {
		if bf := m.bigrams.freq(cand, nextCtx); bf > 0 {
			pCond := float64(bf) / (cf + 10.0)
			pBack := backoffAlpha * m.unigramPriorFreq(nextCtx) / nMass
			if pBack < 1e-12 {
				pBack = 1e-12
			}
			lift := math.Log10(pCond / pBack)
			if lift < 0.20 {
				lift = 0.20
			}
			if lift > 2.6 {
				lift = 2.6
			}
			bonus += 0.65*lift + 0.25*math.Log10(float64(bf)+1.0)
		}
	}

	if bonus > 3.8 {
		bonus = 3.8
	}
	return bonus
}

// suggestRealWordContext performs conservative, high-precision contextual disambiguation
// for rare valid forms (outside top unigrams, e.g. "ват" vs "ватт" after a number,
// "метал" vs "металл" after a preposition) when:
//  1. The observed form has zero unigram frequency (rare Layer-2 form) AND zero bigram
//     evidence with both neighbors;
//  2. A close single-edit high-frequency unigram candidate (double-letter/phonetic cost <= 0.55)
//     exists with strong bigram evidence in the observed context.
//
// In all contrastive clean contexts (e.g. "он метал копье", "купить вату"), this returns nil
// so Zero-Harm Broken Rate stays unaffected.
func (m *unigramModel) suggestRealWordContext(word, prevCtx, nextCtx string, opts Options) ([]Candidate, float64) {
	if m == nil || m.bigrams == nil || m.bigrams.count == 0 || m.words == nil || m.deletes == nil {
		return nil, 0
	}
	if opts.DisableBigrams || opts.DisableRealWordContext || opts.ByWords || (prevCtx == "" && nextCtx == "") {
		return nil, 0
	}
	q := normalizeKey(word)
	if len(q) > 64 || !isPureCyrillicWord(q) || strings.ContainsRune(q, '-') {
		return nil, 0
	}
	qRunes := []rune(q)
	if len(qRunes) < 3 || len(qRunes) > 20 {
		return nil, 0
	}

	// Only consider rare Layer-2 valid words that are NOT in the frequent unigrams table.
	// Frequent valid words (in top unigrams) are preserved to avoid real-word false positives.
	if id, freq, ok := m.words.lookup(q); ok && id != 0 && freq > 0 {
		return nil, 0
	}

	// If the observed word itself already has any bigram evidence with either neighbor, keep it!
	if (prevCtx != "" && m.bigrams.freq(prevCtx, q) > 0) || (nextCtx != "" && m.bigrams.freq(q, nextCtx) > 0) {
		return nil, 0
	}

	// Search raw edit distance 1 candidates only (specifically double-letter / phonetic confusions)
	var scratch []rune
	var delHashes [40]uint64
	hashes := collectPrefixDeleteHashes(q, 1, symSpellPrefixLen, &scratch, delHashes[:0])

	seen := make(map[uint32]struct{}, 16)
	var bestCand Candidate
	hasBest := false

	minBigram := uint32(35)
	minUnigram := uint32(50)
	if opts.Profile == ProfileBalanced {
		minBigram = 20
		minUnigram = 30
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
			if rawEditDistanceLE(qRunes, cRunes, 1) > 1 {
				continue
			}
			cost := WeightedEditCost(q, candWord)
			// Only accept very close orthographic confusions (double-letter 0.50 or soft/hard/phonetic <= 0.55)
			if cost > 0.55 {
				continue
			}
			// Only recover a MISSING doubled letter (len(cand) == len(q) + 1, e.g. "ват"->"ватт",
			// "метал"->"металл", "соре"->"ссоре"). Never drop a doubled letter from a valid Russian
			// adjective/participle (e.g. "со сменной обувью" must NEVER become "со сменой обувью").
			if len(cRunes) != len(qRunes)+1 || !isDoubleLetterConfusion(qRunes, cRunes) {
				continue
			}
			freq := m.words.freq(id)
			if freq < minUnigram {
				continue
			}
			leftBF := uint32(0)
			if prevCtx != "" {
				leftBF = m.bigrams.freq(prevCtx, candWord)
			}
			rightBF := uint32(0)
			if nextCtx != "" {
				rightBF = m.bigrams.freq(candWord, nextCtx)
			}
			maxBF := leftBF
			if rightBF > maxBF {
				maxBF = rightBF
			}
			if maxBF < minBigram {
				continue
			}
			// Zero-Harm evidence rule for real-word edits in ProfileSafe:
			// Unilateral bigrams (even with high counts like "сумма для", "сумму около",
			// "что технологии") can overwrite valid words ("сума для хлеба", "технологи придут").
			// Therefore ProfileSafe allows overwriting a valid Layer-2 word ONLY on:
			//   (a) numeric unit context ("60 ват" -> "60 ватт"), or
			//   (b) bilateral bigram confirmation (both left AND right neighbors confirm the candidate
			//       while the original word has 0 bigram frequency on both sides).
			if opts.Profile == ProfileSafe {
				numericUnit := prevCtx == bigramNumToken && leftBF >= minBigram
				bilateral := leftBF >= 30 && rightBF >= 30
				if !numericUnit && !bilateral {
					continue
				}
			}

			score := math.Log10(float64(maxBF)+1.0) + 0.35*math.Log10(float64(freq)+1.0) - 2.0*cost
			c := Candidate{
				Word:  candWord,
				Cost:  cost,
				Score: math.Round(score*1000) / 1000,
				Freq:  freq,
			}
			if !hasBest || c.Score > bestCand.Score || (c.Score == bestCand.Score && c.Word < bestCand.Word) {
				bestCand = c
				hasBest = true
			}
		}
	}

	if !hasBest {
		return nil, 0
	}
	return []Candidate{bestCand}, 0.88
}

// isDoubleLetterConfusion returns true when a and b differ strictly by doubling/undoubling
// one consonant/letter (e.g. "метал"<->"металл", "ват"<->"ватт", "бала"<->"балла").
func isDoubleLetterConfusion(a, b []rune) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) != 1 {
		return false
	}
	// Find first mismatch index i; b[i] must equal b[i-1] or b[i+1], and remaining tails must match
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	// Verify tail matches after skipping b[i]
	for k := i; k < len(a); k++ {
		if a[k] != b[k+1] {
			return false
		}
	}
	return (i > 0 && b[i] == b[i-1]) || (i+1 < len(b) && b[i] == b[i+1])
}
