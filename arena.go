package ruspell

import (
	"hash/maphash"
	"unsafe"
)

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
	arena    []byte
	arenaStr string
	offsets  []uint32 // indexed by wordID (1..N); entry 0 is unused sentinel
	lengths  []uint8
	freqs    []uint32 // 0 means valid dictionary word without frequency weight
	slots    []wordSlot
	count    int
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
