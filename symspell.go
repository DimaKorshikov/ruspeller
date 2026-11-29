package ruspell

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	symSpellMaxEdit    = 2
	symSpellPrefixLen  = 7
	symSpellMaxBucket  = 24 // top-N highest-frequency words retained per delete bucket
)

// unigramModel holds the immutable pointer-free valid-word table, unigram frequencies,
// and prefix SymSpell delete-index.
type unigramModel struct {
	words      *compactWordTable
	deletes    *compactDeleteIndex
	unigramCnt int
	maxFreq    uint32
}

// buildUnigramModel constructs a compact flat-arena SymSpell index from word->freq entries
// and optional valid-only words (freq == 0, used for Zero-Harm protection without polluting typo candidates).
func buildUnigramModel(unigrams map[string]uint32, validOnly []string) *unigramModel {
	totalExpected := len(unigrams) + len(validOnly)
	words := newCompactWordTable(totalExpected)

	// Insert frequency-weighted unigrams first and keep track of their IDs
	type wf struct {
		id   uint32
		freq uint32
	}
	indexed := make([]wf, 0, len(unigrams))
	var maxFreq uint32
	for raw, freq := range unigrams {
		norm := normalizeKey(raw)
		if !isPureCyrillicWord(norm) || strings.ContainsRune(norm, '-') {
			continue
		}
		if freq == 0 {
			freq = 1
		}
		id := words.upsert(norm, freq)
		if id != 0 {
			indexed = append(indexed, wf{id: id, freq: freq})
			if freq > maxFreq {
				maxFreq = freq
			}
		}
	}

	// Insert valid-only words (freq=0) for Zero-Harm protection
	for _, raw := range validOnly {
		norm := normalizeKey(raw)
		if norm == "" || len(norm) > 255 {
			continue
		}
		words.upsert(norm, 0)
	}
	words.freeze()

	// Sort unigrams by descending frequency so each delete bucket naturally keeps
	// the highest-frequency Russian candidates when capped at symSpellMaxBucket.
	sort.Slice(indexed, func(i, j int) bool {
		if indexed[i].freq != indexed[j].freq {
			return indexed[i].freq > indexed[j].freq
		}
		return indexed[i].id < indexed[j].id
	})

	// Build temporary hash -> []wordID map, then pack into a single GC-free flat slice
	tempBuckets := make(map[uint64][]uint32, len(indexed)*8)
	var scratch []rune
	var delHashes []uint64
	for _, item := range indexed {
		w := words.wordString(item.id)
		rCount := utf8.RuneCountInString(w)
		if rCount < 3 {
			continue
		}
		delHashes = collectPrefixDeleteHashes(w, symSpellMaxEdit, symSpellPrefixLen, &scratch, delHashes[:0])
		for _, h := range delHashes {
			lst := tempBuckets[h]
			if len(lst) >= symSpellMaxBucket {
				continue
			}
			// Deduplicate same wordID within one delete key
			if len(lst) > 0 && lst[len(lst)-1] == item.id {
				continue
			}
			tempBuckets[h] = append(lst, item.id)
		}
	}

	// Pack tempBuckets into pointer-free compactDeleteIndex + Bloom filter
	nKeys := len(tempBuckets)
	totalPostings := 0
	for _, lst := range tempBuckets {
		totalPostings += len(lst)
	}

	bucketCap := nKeys*10/7 + 16
	if bucketCap < 32 {
		bucketCap = 32
	}
	bloom := newBloomFilter(nKeys)
	buckets := make([]deleteBucket, bucketCap)
	postings := make([]uint32, 0, totalPostings)
	nBuckets := uint32(bucketCap)

	for h, lst := range tempBuckets {
		nz := nonZeroHash(h)
		bloom.addHash(nz)
		off := uint32(len(postings))
		postings = append(postings, lst...)

		idx := fastRange(uint32(nz^(nz>>32)), nBuckets)
		for buckets[idx].keyHash != 0 {
			idx++
			if idx == nBuckets {
				idx = 0
			}
		}
		buckets[idx] = deleteBucket{
			keyHash: nz,
			postOff: off,
			postLen: uint16(len(lst)),
		}
	}

	return &unigramModel{
		words:      words,
		deletes:    &compactDeleteIndex{bloom: bloom, buckets: buckets, postings: postings, keys: nKeys},
		unigramCnt: len(indexed),
		maxFreq:    maxFreq,
	}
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

// suggestTypo queries the flat-arena SymSpell index and ranks candidates via Noisy Channel:
//   score(w) = log10(freq(w) + 1) - lambda * WeightedEditCost(query, w)
// Returns nil if no candidate passes the Zero-Harm confidence threshold.
func (m *unigramModel) suggestTypo(word string, opts Options) ([]Candidate, float64) {
	if m == nil || m.words == nil || m.deletes == nil || m.unigramCnt == 0 {
		return nil, 0
	}
	q := normalizeKey(word)
	if !isPureCyrillicWord(q) || strings.ContainsRune(q, '-') {
		return nil, 0
	}
	qRunes := []rune(q)
	qLen := len(qRunes)
	if qLen < 3 {
		return nil, 0
	}

	// Known valid word in ProfileSafe -> never touch
	if id, _, ok := m.words.lookup(q); ok && id != 0 && opts.Profile == ProfileSafe {
		return nil, 0
	}

	// Zero-Harm edit budget: short words (3..4 runes) allow at most raw edit distance 1
	maxRawEdit := 2
	if qLen <= 4 {
		maxRawEdit = 1
	}

	var scratch []rune
	var delHashes [40]uint64
	hashes := collectPrefixDeleteHashes(q, maxRawEdit, symSpellPrefixLen, &scratch, delHashes[:0])

	// Collect unique candidate wordIDs
	seen := make(map[uint32]struct{}, 32)
	var cands []Candidate

	lambda := 3.8
	if opts.Profile == ProfileBalanced {
		lambda = 3.2
	}

	maxCost := 1.25
	if qLen == 3 {
		maxCost = 0.70
	} else if qLen == 4 {
		maxCost = 0.95
	} else if maxRawEdit == 2 {
		if opts.Profile == ProfileBalanced {
			maxCost = 1.95
		} else {
			maxCost = 1.80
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
			if cost > maxCost {
				continue
			}
			freq := m.words.freq(id)
			// Short 3-4 letter words require stronger frequency support in ProfileSafe
			if opts.Profile == ProfileSafe && qLen == 3 && m.maxFreq >= 100 && freq < 5 {
				continue
			}
			score := math.Log10(float64(freq)+1.0) - lambda*cost
			cands = append(cands, Candidate{
				Word:  candWord,
				Cost:  cost,
				Score: math.Round(score*1000) / 1000,
				Freq:  freq,
			})
		}
	}

	if len(cands) == 0 {
		return nil, 0
	}

	sort.Slice(cands, func(i, j int) bool {
		if cands[i].Score != cands[j].Score {
			return cands[i].Score > cands[j].Score
		}
		if cands[i].Cost != cands[j].Cost {
			return cands[i].Cost < cands[j].Cost
		}
		return cands[i].Freq > cands[j].Freq
	})

	limit := opts.maxCandidates()
	if len(cands) > limit {
		cands = cands[:limit]
	}

	// Compute normalized confidence in [0.50 .. 0.99]
	top := cands[0]
	conf := 0.96 - 0.18*top.Cost
	if len(cands) > 1 {
		margin := top.Score - cands[1].Score
		if margin < 0.35 {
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
	return cands, math.Round(conf*100) / 100
}

// parseUnigramsTSV parses a plain or gzipped TSV of "word<TAB>freq" (or single-column word list).
func parseUnigramsTSV(data []byte) (map[string]uint32, error) {
	r, closer, err := maybeGunzip(data)
	if err != nil {
		return nil, err
	}
	defer closer()

	out := make(map[string]uint32, 4096)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		word, rest, hasTab := strings.Cut(line, "\t")
		word = strings.TrimSpace(word)
		if word == "" {
			continue
		}
		var freq uint32 = 1
		if hasTab {
			if fStr, _, _ := strings.Cut(strings.TrimSpace(rest), "\t"); fStr != "" {
				if v, err := strconv.ParseUint(fStr, 10, 32); err == nil {
					freq = uint32(v)
				}
			}
		}
		norm := normalizeKey(word)
		if prev := out[norm]; freq > prev {
			out[norm] = freq
		}
	}
	return out, sc.Err()
}

// parseWordList parses a plain or gzipped line- or TSV-formatted list (uses column 0).
func parseWordList(data []byte) ([]string, error) {
	r, closer, err := maybeGunzip(data)
	if err != nil {
		return nil, err
	}
	defer closer()

	var words []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		col0, _, _ := strings.Cut(line, "\t")
		col0 = strings.TrimSpace(col0)
		if col0 != "" {
			words = append(words, col0)
		}
	}
	return words, sc.Err()
}

// parseOverridesTSV parses "wrong<TAB>right" override lines.
func parseOverridesTSV(data []byte) (map[string]string, error) {
	r, closer, err := maybeGunzip(data)
	if err != nil {
		return nil, err
	}
	defer closer()

	out := make(map[string]string)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		k = normalizeKey(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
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
