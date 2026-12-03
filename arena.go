package ruspell

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"math"
	"sort"
	"strings"
	"unicode/utf8"
	"unsafe"
)

// ErrModelLimitExceeded is returned when a model file or decompressed stream exceeds
// the safety resource budget (compressed size, decompressed size, entry count, or arena size).
var ErrModelLimitExceeded = errors.New("ruspell: model resource limit exceeded")

const (
	maxModelWordBytes = 255
	maxModelWordRunes = 255
)

type modelLoadLimits struct {
	maxManifestBytes     int
	maxCompressedBytes   int
	maxDecompressedBytes int64
	maxUnigramEntries    int
	maxValidWordEntries  int
	maxBigramEntries     int
	maxListEntries       int
	maxArenaBytes        int
	maxDeleteIndexBytes  int
	maxBigramIndexBytes  int
}

var defaultModelLoadLimits = modelLoadLimits{
	maxManifestBytes:     1 << 20,   // 1 MiB
	maxCompressedBytes:   32 << 20,  // 32 MiB
	maxDecompressedBytes: 128 << 20, // 128 MiB
	maxUnigramEntries:    500_000,
	maxValidWordEntries:  5_000_000,
	maxBigramEntries:     2_000_000,
	maxListEntries:       1_000_000,
	maxArenaBytes:        64 << 20,  // 64 MiB
	maxDeleteIndexBytes:  128 << 20, // 128 MiB
	maxBigramIndexBytes:  64 << 20,  // 64 MiB
}

var activeLoadLimits = defaultModelLoadLimits

type limitCheckedReader struct {
	r         io.Reader
	remaining int64
}

func (l *limitCheckedReader) Read(p []byte) (int, error) {
	if l.remaining < 0 {
		return 0, ErrModelLimitExceeded
	}
	if int64(len(p)) > l.remaining+1 {
		p = p[:l.remaining+1]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	if l.remaining < 0 {
		return 0, fmt.Errorf("%w: decompressed stream exceeds limit", ErrModelLimitExceeded)
	}
	return n, err
}

func limitedDecompressChecked(data []byte, limits modelLoadLimits) (*limitCheckedReader, func(), error) {
	if len(data) > limits.maxCompressedBytes {
		return nil, func() {}, fmt.Errorf("%w: compressed payload %d > %d bytes", ErrModelLimitExceeded, len(data), limits.maxCompressedBytes)
	}
	r, closer, err := maybeGunzip(data)
	if err != nil {
		return nil, func() {}, err
	}
	return &limitCheckedReader{r: r, remaining: limits.maxDecompressedBytes}, closer, nil
}

func limitedDecompressReader(data []byte, limits modelLoadLimits) (io.Reader, func(), error) {
	return limitedDecompressChecked(data, limits)
}

// Hardware-accelerated hash seed (runtime AES-NI on x86_64/arm64, zero allocations).
var arenaHashSeed = maphash.MakeSeed()

func hashBytes(b []byte) uint64 {
	return maphash.Bytes(arenaHashSeed, b)
}

func hashString(s string) uint64 {
	return maphash.String(arenaHashSeed, s)
}

// fastRange maps a uniform 32-bit hash into [0, n) with one 64-bit multiply (Lemire).
func fastRange(h uint32, n uint32) uint32 {
	return uint32((uint64(h) * uint64(n)) >> 32)
}

// --- bloomFilter: flat pointer-free bitset for O(1) delete-key rejection ---

type bloomFilter struct {
	bits []uint64
	mask uint64 // len(bits)*64 - 1 (power-of-two bit count)
}

func newBloomFilter(expectedKeys int) *bloomFilter {
	// ~10 bits per key rounded up to power of two -> ~1.5% false positive rate with 3 probes.
	minBits := uint64(expectedKeys) * 10
	if minBits < 1024 {
		minBits = 1024
	}
	numBits := uint64(1)
	for numBits < minBits {
		numBits <<= 1
	}
	return &bloomFilter{
		bits: make([]uint64, numBits/64),
		mask: numBits - 1,
	}
}

func (b *bloomFilter) addHash(h uint64) {
	if b == nil || len(b.bits) == 0 {
		return
	}
	h1 := h
	h2 := (h >> 32) | (h << 32) | 1
	for i := uint64(0); i < 3; i++ {
		pos := (h1 + i*h2) & b.mask
		b.bits[pos>>6] |= 1 << (pos & 63)
	}
}

func (b *bloomFilter) mayContainHash(h uint64) bool {
	if b == nil || len(b.bits) == 0 {
		return false
	}
	h1 := h
	h2 := (h >> 32) | (h << 32) | 1
	for i := uint64(0); i < 3; i++ {
		pos := (h1 + i*h2) & b.mask
		if b.bits[pos>>6]&(1<<(pos&63)) == 0 {
			return false
		}
	}
	return true
}

// --- compactWordTable: GC-pointer-free byte arena + open-addressed lookup (word -> id, freq) ---

type wordSlot struct {
	id  uint32 // 1-based word ID; 0 means empty slot
	tag uint16 // upper 16 bits of hash for cache-friendly mismatch filtering
	_   uint16
}

// compactWordTable stores normalized words (<= 255 UTF-8 bytes) and their frequencies
// in flat pointer-free slices. Read-only after freeze().
type compactWordTable struct {
	arena         []byte
	arenaStr      string
	offsets       []uint32 // indexed by wordID (1..N); entry 0 is unused sentinel
	lengths       []uint8
	freqs         []uint32 // 0 means valid dictionary word without frequency weight
	slots         []wordSlot
	count         int
	contentDigest [32]byte // deterministic SHA-256 over canonical (word, freq) entries
}

func newCompactWordTable(expectedWords int) *compactWordTable {
	if expectedWords < 16 {
		expectedWords = 16
	}
	slotCap := expectedWords*10/7 + 16
	arenaHint := expectedWords*16 + 64
	t := &compactWordTable{
		arena:   make([]byte, 1, arenaHint), // sentinel byte at 0
		offsets: make([]uint32, 1, expectedWords+1),
		lengths: make([]uint8, 1, expectedWords+1),
		freqs:   make([]uint32, 1, expectedWords+1),
		slots:   make([]wordSlot, slotCap),
	}
	return t
}

func (t *compactWordTable) Len() int {
	if t == nil {
		return 0
	}
	return t.count
}

func (t *compactWordTable) wordBytes(id uint32) []byte {
	off := t.offsets[id]
	ln := uint32(t.lengths[id])
	return t.arena[off : off+ln]
}

func (t *compactWordTable) wordString(id uint32) string {
	off := t.offsets[id]
	ln := uint32(t.lengths[id])
	if t.arenaStr != "" {
		return t.arenaStr[off : off+ln]
	}
	return string(t.arena[off : off+ln])
}

func (t *compactWordTable) freq(id uint32) uint32 {
	return t.freqs[id]
}

// lookup returns (wordID, freq, found) without heap allocations.
func (t *compactWordTable) lookup(word string) (uint32, uint32, bool) {
	if t == nil || len(word) == 0 || len(word) > 255 || len(t.slots) == 0 {
		return 0, 0, false
	}
	h := hashString(word)
	tag := uint16(h >> 48)
	nSlots := uint32(len(t.slots))
	idx := fastRange(uint32(h), nSlots)
	for {
		s := t.slots[idx]
		if s.id == 0 {
			return 0, 0, false
		}
		if s.tag == tag && int(t.lengths[s.id]) == len(word) {
			off := t.offsets[s.id]
			if t.arenaStr != "" {
				if t.arenaStr[off:off+uint32(len(word))] == word {
					return s.id, t.freqs[s.id], true
				}
			} else if string(t.arena[off:off+uint32(len(word))]) == word {
				return s.id, t.freqs[s.id], true
			}
		}
		idx++
		if idx == nSlots {
			idx = 0
		}
	}
}

// upsert inserts a normalized word or increases its frequency if already present.
// Must only be called during single-threaded table construction before freeze().
func (t *compactWordTable) upsert(word string, freq uint32) uint32 {
	if len(word) == 0 || len(word) > 255 {
		return 0
	}
	if (t.count+1)*10 >= len(t.slots)*7 {
		t.rehash(len(t.slots) * 2)
	}
	h := hashString(word)
	tag := uint16(h >> 48)
	nSlots := uint32(len(t.slots))
	idx := fastRange(uint32(h), nSlots)
	for {
		s := t.slots[idx]
		if s.id == 0 {
			off := uint32(len(t.arena))
			t.arena = append(t.arena, word...)
			id := uint32(len(t.offsets))
			t.offsets = append(t.offsets, off)
			t.lengths = append(t.lengths, uint8(len(word)))
			t.freqs = append(t.freqs, freq)
			t.slots[idx] = wordSlot{id: id, tag: tag}
			t.count++
			return id
		}
		if s.tag == tag && int(t.lengths[s.id]) == len(word) {
			off := t.offsets[s.id]
			if string(t.arena[off:off+uint32(len(word))]) == word {
				if freq > t.freqs[s.id] {
					t.freqs[s.id] = freq
				}
				return s.id
			}
		}
		idx++
		if idx == nSlots {
			idx = 0
		}
	}
}

func (t *compactWordTable) rehash(newCap int) {
	newSlots := make([]wordSlot, newCap)
	nSlots := uint32(newCap)
	for id := uint32(1); id < uint32(len(t.offsets)); id++ {
		b := t.wordBytes(id)
		h := hashBytes(b)
		tag := uint16(h >> 48)
		idx := fastRange(uint32(h), nSlots)
		for newSlots[idx].id != 0 {
			idx++
			if idx == nSlots {
				idx = 0
			}
		}
		newSlots[idx] = wordSlot{id: id, tag: tag}
	}
	t.slots = newSlots
}

// freeze locks the backing byte slice into an immutable string view for zero-alloc reads.
func (t *compactWordTable) freeze() {
	if t == nil || len(t.arena) == 0 {
		return
	}
	t.arenaStr = unsafe.String(&t.arena[0], len(t.arena))
}

// exportWords extracts stored unigrams (freq > 0) and valid-only words (freq == 0)
// from the compact arena so incremental LoadTable calls need zero retained staging maps.
func (t *compactWordTable) exportWords() (map[string]uint32, []string) {
	if t == nil || t.count == 0 {
		return nil, nil
	}
	unigrams := make(map[string]uint32)
	var validOnly []string
	for id := uint32(1); id < uint32(len(t.offsets)); id++ {
		w := string(t.wordBytes(id))
		if f := t.freqs[id]; f > 0 {
			unigrams[w] = f
		} else {
			validOnly = append(validOnly, w)
		}
	}
	return unigrams, validOnly
}

// --- compactDeleteIndex: pointer-free SymSpell delete-key -> []wordID posting index ---

type deleteBucket struct {
	keyHash uint64 // 0 is reserved for empty slot (mapped to 1 on insert/lookup)
	postOff uint32
	postLen uint16
	_       uint16
}

type compactDeleteIndex struct {
	bloom    *bloomFilter
	buckets  []deleteBucket
	postings []uint32
	keys     int
}

func nonZeroHash(h uint64) uint64 {
	if h == 0 {
		return 1
	}
	return h
}

func (d *compactDeleteIndex) lookup(keyHash uint64) []uint32 {
	if d == nil || len(d.buckets) == 0 {
		return nil
	}
	h := nonZeroHash(keyHash)
	if !d.bloom.mayContainHash(h) {
		return nil
	}
	nBuckets := uint32(len(d.buckets))
	idx := fastRange(uint32(h^(h>>32)), nBuckets)
	for {
		b := d.buckets[idx]
		if b.keyHash == 0 {
			return nil
		}
		if b.keyHash == h {
			end := b.postOff + uint32(b.postLen)
			return d.postings[b.postOff:end]
		}
		idx++
		if idx == nBuckets {
			idx = 0
		}
	}
}

// --- compactValidSet: 48-bit radix-partitioned pointer-free set for millions of valid words ---
//
// Stores 3M+ canonical Russian wordforms in ~11.5 MB RAM with ZERO GC pointers
// (false collision probability ~1e-8, O(log(N/65536)) ~= 6 comparisons per lookup).

type compactValidSet struct {
	offsets       [65537]uint32 // bucket boundaries indexed by top 16 bits of 64-bit hash
	suffixes      []uint32      // lower 32 bits of hash, sorted ascending within each bucket
	count         int
	contentDigest [32]byte // deterministic SHA-256 over sorted unique normalized words
}

func (v *compactValidSet) Len() int {
	if v == nil {
		return 0
	}
	return v.count
}

func (v *compactValidSet) contains(norm string) bool {
	if v == nil || v.count == 0 || norm == "" {
		return false
	}
	h := hashString(norm)
	b := h >> 48
	target := uint32(h)
	lo := v.offsets[b]
	hi := v.offsets[b+1]
	for lo < hi {
		mid := lo + (hi-lo)/2
		val := v.suffixes[mid]
		if val < target {
			lo = mid + 1
		} else if val > target {
			hi = mid
		} else {
			return true
		}
	}
	return false
}

func sortAndDedupValidBuckets(v *compactValidSet) int {
	s := v.suffixes
	write := uint32(0)
	for b := 0; b < 65536; b++ {
		start := v.offsets[b]
		end := v.offsets[b+1]
		// Insertion sort is optimal for small buckets (~45 uint32s, L1-resident, 0 allocs)
		for i := start + 1; i < end; i++ {
			key := s[i]
			j := i
			for j > start && s[j-1] > key {
				s[j] = s[j-1]
				j--
			}
			s[j] = key
		}
		v.offsets[b] = write
		for i := start; i < end; i++ {
			if i == start || s[i] != s[i-1] {
				s[write] = s[i]
				write++
			}
		}
	}
	v.offsets[65536] = write
	v.suffixes = s[:write]
	v.count = int(write)
	return int(write)
}

func buildValidSetFromWords(words []string) *compactValidSet {
	if len(words) == 0 {
		return nil
	}
	normWords := make([]string, 0, len(words))
	for _, raw := range words {
		norm := normalizeKey(raw)
		if norm == "" || len(norm) > 255 {
			continue
		}
		normWords = append(normWords, norm)
	}
	if len(normWords) == 0 {
		return nil
	}
	sort.Strings(normWords)
	uniq := normWords[:0]
	for _, w := range normWords {
		if len(uniq) == 0 || uniq[len(uniq)-1] != w {
			uniq = append(uniq, w)
		}
	}

	v := &compactValidSet{}
	var counts [65536]uint32
	for _, w := range uniq {
		h := hashString(w)
		counts[h>>48]++
	}
	var off uint32
	for b := 0; b < 65536; b++ {
		v.offsets[b] = off
		off += counts[b]
	}
	v.offsets[65536] = off
	v.suffixes = make([]uint32, len(uniq))
	var cursor [65536]uint32
	copy(cursor[:], v.offsets[:65536])

	dh := sha256.New()
	var lb [8]byte
	for _, w := range uniq {
		h := hashString(w)
		b := h >> 48
		v.suffixes[cursor[b]] = uint32(h)
		cursor[b]++
		binary.LittleEndian.PutUint64(lb[:], uint64(len(w)))
		_, _ = dh.Write(lb[:])
		_, _ = io.WriteString(dh, w)
	}
	copy(v.contentDigest[:], dh.Sum(nil))
	sortAndDedupValidBuckets(v)
	v.count = len(uniq)
	return v
}

// streamWordHashes decodes plain TSV or front-coded-v1 (optionally gzipped) word lists
// with zero per-word heap allocations, enforcing UTF-8 validity, prefix/length bounds,
// and resource budgets before invoking fn(hash64, wordBytes) for every entry.
// Also reports whether the decoded normalized word stream is strictly ascending in UTF-8
// byte order (which mathematically guarantees 100% uniqueness without any hash collisions
// and with zero extra memory).
func streamWordHashes(data []byte, forceFrontCoded bool, maxEntries int, limits modelLoadLimits, fn func(h uint64, wordBytes []byte)) (int, bool, error) {
	r, closer, err := limitedDecompressReader(data, limits)
	if err != nil {
		return 0, false, err
	}
	defer closer()

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

	frontCoded := forceFrontCoded
	firstLine := true
	prevBytes := make([]byte, 0, 128)
	var runeOff [maxModelWordRunes + 2]uint16 // runeOff[k] = byte offset of k-th rune in prevBytes
	prevRuneLen := 0
	var candBytesBuf [maxModelWordBytes + 8]byte
	var candOff [maxModelWordRunes + 2]uint16
	var normBuf [maxModelWordBytes + 8]byte
	var lastOrderBuf [maxModelWordBytes + 8]byte
	lastOrderLen := 0
	strictlySorted := true
	count := 0
	lineNo := 0

	for sc.Scan() {
		lineNo++
		line := sc.Bytes()
		// Fast trim CR/space without extra work
		for len(line) > 0 && (line[len(line)-1] == '\r' || line[len(line)-1] == ' ') {
			line = line[:len(line)-1]
		}
		if len(line) == 0 {
			continue
		}
		if line[0] == '#' {
			if firstLine && bytes.Equal(line, []byte("# front-coded-v1")) {
				frontCoded = true
			}
			firstLine = false
			continue
		}
		firstLine = false

		if !utf8.Valid(line) {
			return 0, false, fmt.Errorf("ruspell: line %d contains invalid UTF-8", lineNo)
		}

		var wordBytes []byte
		if frontCoded {
			pLen := 0
			i := 0
			for i < len(line) && line[i] >= '0' && line[i] <= '9' {
				pLen = pLen*10 + int(line[i]-'0')
				if pLen > maxModelWordRunes {
					return 0, false, fmt.Errorf("ruspell: line %d front-coded prefix %d exceeds max %d", lineNo, pLen, maxModelWordRunes)
				}
				i++
			}
			if i == 0 {
				return 0, false, fmt.Errorf("ruspell: line %d missing front-coded prefix length", lineNo)
			}
			if pLen > prevRuneLen {
				return 0, false, fmt.Errorf("ruspell: line %d front-coded prefix %d exceeds previous word length %d", lineNo, pLen, prevRuneLen)
			}
			if pLen >= len(runeOff) {
				return 0, false, fmt.Errorf("ruspell: line %d front-coded prefix %d out of range", lineNo, pLen)
			}
			bytePos := int(runeOff[pLen])
			if bytePos > len(prevBytes) {
				return 0, false, fmt.Errorf("ruspell: line %d corrupt front-coded offset", lineNo)
			}

			// Decode into candidate buffer BEFORE mutating prevBytes / runeOff state
			candBytes := append(candBytesBuf[:0], prevBytes[:bytePos]...)
			candRuneLen := pLen
			suffix := line[i:]

			for j := 0; j < len(suffix); {
				b0 := suffix[j]
				if b0 < 0x80 {
					if len(candBytes)+1 > maxModelWordBytes || candRuneLen+1 > maxModelWordRunes {
						return 0, false, fmt.Errorf("ruspell: line %d decoded word exceeds %d bytes/runes", lineNo, maxModelWordBytes)
					}
					candBytes = append(candBytes, b0)
					j++
				} else if (b0 == 0xd0 || b0 == 0xd1) && j+1 < len(suffix) {
					if len(candBytes)+2 > maxModelWordBytes || candRuneLen+1 > maxModelWordRunes {
						return 0, false, fmt.Errorf("ruspell: line %d decoded word exceeds %d bytes/runes", lineNo, maxModelWordBytes)
					}
					b1 := suffix[j+1]
					if b0 == 0xd1 && b1 == 0x91 { // 'ё' -> 'е' (0xd0 0xb5)
						candBytes = append(candBytes, 0xd0, 0xb5)
					} else {
						candBytes = append(candBytes, b0, b1)
					}
					j += 2
				} else {
					ru, sz := utf8.DecodeRune(suffix[j:])
					if ru == utf8.RuneError && sz == 1 {
						return 0, false, fmt.Errorf("ruspell: line %d invalid UTF-8 rune", lineNo)
					}
					if ru == 'ё' || ru == 'Ё' {
						ru = 'е'
					}
					need := utf8.RuneLen(ru)
					if len(candBytes)+need > maxModelWordBytes || candRuneLen+1 > maxModelWordRunes {
						return 0, false, fmt.Errorf("ruspell: line %d decoded word exceeds %d bytes/runes", lineNo, maxModelWordBytes)
					}
					candBytes = utf8.AppendRune(candBytes, ru)
					j += sz
				}
				candRuneLen++
				if len(candBytes) > math.MaxUint16 {
					return 0, false, fmt.Errorf("ruspell: line %d decoded word offset overflow", lineNo)
				}
				candOff[candRuneLen] = uint16(len(candBytes))
			}

			if len(candBytes) == 0 {
				return 0, false, fmt.Errorf("ruspell: line %d decoded empty front-coded word", lineNo)
			}

			// Commit validated state to prevBytes / runeOff
			prevBytes = append(prevBytes[:0], candBytes...)
			for k := pLen + 1; k <= candRuneLen; k++ {
				runeOff[k] = candOff[k]
			}
			prevRuneLen = candRuneLen
			wordBytes = prevBytes
		} else {
			col0 := line
			if tab := bytes.IndexByte(line, '\t'); tab >= 0 {
				col0 = bytes.TrimSpace(line[:tab])
			}
			if len(col0) == 0 {
				continue
			}
			needsNorm := false
			for j := 0; j < len(col0); j++ {
				c := col0[j]
				if (c >= 'A' && c <= 'Z') || c == 0xd0 || c == 0xd1 {
					needsNorm = true
					break
				}
			}
			if needsNorm {
				s := normalizeKey(string(col0))
				if len(s) == 0 {
					continue
				}
				if len(s) > maxModelWordBytes {
					return 0, false, fmt.Errorf("ruspell: line %d word length %d exceeds max %d", lineNo, len(s), maxModelWordBytes)
				}
				wordBytes = append(normBuf[:0], s...)
			} else {
				if len(col0) > maxModelWordBytes {
					return 0, false, fmt.Errorf("ruspell: line %d word length %d exceeds max %d", lineNo, len(col0), maxModelWordBytes)
				}
				wordBytes = col0
			}
		}

		if maxEntries > 0 && count >= maxEntries {
			return 0, false, fmt.Errorf("%w: valid_words entry count exceeds limit %d", ErrModelLimitExceeded, maxEntries)
		}
		if strictlySorted && count > 0 {
			if bytes.Compare(wordBytes, lastOrderBuf[:lastOrderLen]) <= 0 {
				strictlySorted = false
			}
		}
		if strictlySorted {
			lastOrderLen = copy(lastOrderBuf[:], wordBytes)
		}
		fn(hashBytes(wordBytes), wordBytes)
		count++
	}
	if err := sc.Err(); err != nil {
		return 0, false, err
	}
	return count, strictlySorted, nil
}

// parseValidSetFromBytes constructs a pointer-free 48-bit compactValidSet directly
// from plain or gzipped TSV / front-coded-v1 data in two streaming passes (zero word-string heap bloat).
// Returns (validSet, rawEntryCount, exactUniqueCount, err).
//
// Exact uniqueness is determined independently of the 48-bit search index:
//   - If the normalized word stream is strictly ascending in UTF-8 byte order (as in the canonical
//     front-coded-v1 model), every entry is mathematically distinct with zero extra RAM and zero
//     48-bit birthday-paradox false rejections.
//   - If the stream is unsorted (e.g. ad-hoc TSV), exact uniqueness is counted via normalized string
//     deduplication bounded by maxArenaBytes.
func parseValidSetFromBytes(data []byte, filename string, maxEntries int, limits modelLoadLimits) (*compactValidSet, int, int, error) {
	if maxEntries <= 0 || maxEntries > limits.maxValidWordEntries {
		maxEntries = limits.maxValidWordEntries
	}
	forceFC := strings.HasSuffix(filename, ".fc") || strings.HasSuffix(filename, ".fc.gz")
	var counts [65536]uint32
	total, strictlySorted, err := streamWordHashes(data, forceFC, maxEntries, limits, func(h uint64, _ []byte) {
		counts[h>>48]++
	})
	if err != nil {
		return nil, 0, 0, err
	}
	if total == 0 {
		return nil, 0, 0, nil
	}
	if total > math.MaxInt32 {
		return nil, 0, 0, fmt.Errorf("%w: valid_words count %d exceeds int32", ErrModelLimitExceeded, total)
	}

	v := &compactValidSet{count: total}
	var off uint64
	for b := 0; b < 65536; b++ {
		v.offsets[b] = uint32(off)
		off += uint64(counts[b])
		if off > math.MaxUint32 {
			return nil, 0, 0, fmt.Errorf("%w: valid_words offset overflow", ErrModelLimitExceeded)
		}
	}
	v.offsets[65536] = uint32(off)
	v.suffixes = make([]uint32, total)
	var cursor [65536]uint32
	copy(cursor[:], v.offsets[:65536])

	// If not strictly sorted, track exact unique normalized words in pass 2 (bounded by maxArenaBytes).
	// If strictly sorted, compute canonical SHA-256 contentDigest directly with zero extra memory.
	var exactSeen map[string]struct{}
	exactSeenBytes := 0
	var exactLimitErr error
	var streamDigest *struct {
		h  io.Writer
		lb [8]byte
	}
	var sortedHash = sha256.New()
	if !strictlySorted {
		exactSeen = make(map[string]struct{}, min(total, 65536))
	} else {
		streamDigest = &struct {
			h  io.Writer
			lb [8]byte
		}{h: sortedHash}
	}

	pass2Total, _, err := streamWordHashes(data, forceFC, maxEntries, limits, func(h uint64, wb []byte) {
		b := h >> 48
		v.suffixes[cursor[b]] = uint32(h)
		cursor[b]++
		if streamDigest != nil {
			binary.LittleEndian.PutUint64(streamDigest.lb[:], uint64(len(wb)))
			_, _ = streamDigest.h.Write(streamDigest.lb[:])
			_, _ = streamDigest.h.Write(wb)
		} else if exactSeen != nil && exactLimitErr == nil {
			if _, ok := exactSeen[string(wb)]; !ok {
				exactSeenBytes += len(wb)
				if limits.maxArenaBytes > 0 && exactSeenBytes > limits.maxArenaBytes {
					exactLimitErr = fmt.Errorf("%w: unsorted valid_words deduplication exceeds arena limit %d", ErrModelLimitExceeded, limits.maxArenaBytes)
					return
				}
				exactSeen[string(wb)] = struct{}{}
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
		return nil, 0, 0, fmt.Errorf("ruspell: inconsistent valid_words pass counts (%d vs %d)", total, pass2Total)
	}

	sortAndDedupValidBuckets(v)
	exactUnique := total
	if exactSeen != nil {
		exactUnique = len(exactSeen)
		sortedWords := make([]string, 0, len(exactSeen))
		for w := range exactSeen {
			sortedWords = append(sortedWords, w)
		}
		sort.Strings(sortedWords)
		dh := sha256.New()
		var lb [8]byte
		for _, w := range sortedWords {
			binary.LittleEndian.PutUint64(lb[:], uint64(len(w)))
			_, _ = dh.Write(lb[:])
			_, _ = io.WriteString(dh, w)
		}
		copy(v.contentDigest[:], dh.Sum(nil))
	} else {
		copy(v.contentDigest[:], sortedHash.Sum(nil))
	}
	v.count = exactUnique
	return v, total, exactUnique, nil
}
