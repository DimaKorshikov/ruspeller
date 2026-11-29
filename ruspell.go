package ruspell

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
)

// Engine is a concurrency-safe Russian spellchecker, EN↔RU keyboard layout fixer,
// and Zero-Harm guardrail engine.
//
// Heavy model arenas are stored immutably behind atomic pointers and shared across
// zero-copy clones created via WithWhitelist, WithOverrides, and WithOptions.
type Engine struct {
	model     *atomic.Pointer[unigramModel]
	manifest  *atomic.Pointer[Manifest]
	whitelist map[string]struct{}
	overrides map[string]string
	opts      Options

	// Staging maps used only during incremental LoadTable calls (protected by loadMu).
	loadMu       *sync.Mutex
	rawUnigrams  map[string]uint32
	rawValidOnly []string
}

// New creates an Engine ready immediately for Zero-Harm guardrails, EN↔RU layout fixing,
// repeat-word detection, and custom whitelists/overrides without requiring disk files.
func New(opts ...Options) *Engine {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	return &Engine{
		model:    &atomic.Pointer[unigramModel]{},
		manifest: &atomic.Pointer[Manifest]{},
		opts:     o,
		loadMu:   &sync.Mutex{},
	}
}

// NewWithUnigrams builds an Engine directly from in-memory unigram frequencies
// and optional valid-only dictionary words.
func NewWithUnigrams(unigrams map[string]uint32, validOnly []string, opts ...Options) *Engine {
	e := New(opts...)
	e.rawUnigrams = unigrams
	e.rawValidOnly = validOnly
	e.model.Store(buildUnigramModel(unigrams, validOnly))
	return e
}

// Load loads a model directory (manifest.json, unigrams.tsv[.gz], valid_words.tsv[.gz],
// whitelist.tsv, overrides.tsv) from disk.
func Load(dir string, opts ...Options) (*Engine, error) {
	return LoadFS(os.DirFS(dir), opts...)
}

// LoadMemory loads model tables from an in-memory map of filename -> bytes
// (ideal for browser WebAssembly thin profile and tests).
func LoadMemory(files map[string][]byte, opts ...Options) (*Engine, error) {
	return LoadFS(NewMemoryFS(files), opts...)
}

// LoadFS loads available model files from any fs.FS.
// Missing optional tables (e.g. valid_words or overrides) are gracefully skipped.
func LoadFS(fsys fs.FS, opts ...Options) (*Engine, error) {
	e := New(opts...)

	if raw, err := fs.ReadFile(fsys, "manifest.json"); err == nil {
		if err := e.LoadTable("manifest.json", raw); err != nil {
			return nil, err
		}
	}

	var unigrams map[string]uint32
	for _, name := range []string{"unigrams.tsv.gz", "unigrams.tsv"} {
		if raw, err := fs.ReadFile(fsys, name); err == nil {
			u, err := parseUnigramsTSV(raw)
			if err != nil {
				return nil, fmt.Errorf("ruspell: parse %s: %w", name, err)
			}
			unigrams = u
			break
		}
	}

	var validOnly []string
	for _, name := range []string{"valid_words.tsv.gz", "valid_words.tsv"} {
		if raw, err := fs.ReadFile(fsys, name); err == nil {
			v, err := parseWordList(raw)
			if err != nil {
				return nil, fmt.Errorf("ruspell: parse %s: %w", name, err)
			}
			validOnly = v
			break
		}
	}

	if len(unigrams) > 0 || len(validOnly) > 0 {
		e.rawUnigrams = unigrams
		e.rawValidOnly = validOnly
		e.model.Store(buildUnigramModel(unigrams, validOnly))
	}

	for _, name := range []string{"whitelist.tsv.gz", "whitelist.tsv"} {
		if raw, err := fs.ReadFile(fsys, name); err == nil {
			wl, err := parseWordList(raw)
			if err != nil {
				return nil, fmt.Errorf("ruspell: parse %s: %w", name, err)
			}
			e = e.WithWhitelist(wl...)
			break
		}
	}

	for _, name := range []string{"overrides.tsv.gz", "overrides.tsv"} {
		if raw, err := fs.ReadFile(fsys, name); err == nil {
			ov, err := parseOverridesTSV(raw)
			if err != nil {
				return nil, fmt.Errorf("ruspell: parse %s: %w", name, err)
			}
			e = e.WithOverrides(ov)
			break
		}
	}

	return e, nil
}

// LoadTable atomically loads or updates a named model table in-place (thread-safe
// under -race, designed for lazy browser WASM fetching).
// Supported names: "manifest.json", "unigrams.tsv", "unigrams.tsv.gz",
// "valid_words.tsv", "valid_words.tsv.gz".
func (e *Engine) LoadTable(name string, data []byte) error {
	if e == nil {
		return errors.New("ruspell: nil engine")
	}
	base := path.Base(name)
	e.loadMu.Lock()
	defer e.loadMu.Unlock()

	switch base {
	case "manifest.json":
		var m Manifest
		if err := json.Unmarshal(data, &m); err != nil {
			return fmt.Errorf("ruspell: parse manifest.json: %w", err)
		}
		if m.SchemaVersion > ModelSchemaVersion {
			return fmt.Errorf("ruspell: unsupported model schema_version %d (engine supports <= %d)",
				m.SchemaVersion, ModelSchemaVersion)
		}
		e.manifest.Store(&m)
		return nil
	case "unigrams.tsv", "unigrams.tsv.gz":
		u, err := parseUnigramsTSV(data)
		if err != nil {
			return fmt.Errorf("ruspell: parse %s: %w", base, err)
		}
		e.rawUnigrams = u
		e.model.Store(buildUnigramModel(e.rawUnigrams, e.rawValidOnly))
		return nil
	case "valid_words.tsv", "valid_words.tsv.gz":
		v, err := parseWordList(data)
		if err != nil {
			return fmt.Errorf("ruspell: parse %s: %w", base, err)
		}
		e.rawValidOnly = v
		e.model.Store(buildUnigramModel(e.rawUnigrams, e.rawValidOnly))
		return nil
	default:
		return fmt.Errorf("ruspell: unknown table %q", name)
	}
}

// WithWhitelist returns a lightweight zero-copy clone of Engine sharing the heavy
// read-only model arenas while adding protected words (brands, domain terms).
func (e *Engine) WithWhitelist(words ...string) *Engine {
	cp := e.shallowClone()
	wl := make(map[string]struct{}, len(e.whitelist)+len(words))
	for k := range e.whitelist {
		wl[k] = struct{}{}
	}
	for _, w := range words {
		norm := normalizeKey(strings.TrimSpace(w))
		if norm != "" {
			wl[norm] = struct{}{}
		}
	}
	cp.whitelist = wl
	return cp
}

// WithOverrides returns a lightweight zero-copy clone of Engine sharing the heavy
// read-only model arenas while layering high-priority deterministic word overrides.
func (e *Engine) WithOverrides(pairs map[string]string) *Engine {
	cp := e.shallowClone()
	ov := make(map[string]string, len(e.overrides)+len(pairs))
	for k, v := range e.overrides {
		ov[k] = v
	}
	for k, v := range pairs {
		nk := normalizeKey(strings.TrimSpace(k))
		nv := strings.TrimSpace(v)
		if nk != "" && nv != "" {
			ov[nk] = nv
		}
	}
	cp.overrides = ov
	return cp
}

// WithOptions returns a lightweight zero-copy clone of Engine with new default Options.
func (e *Engine) WithOptions(opts Options) *Engine {
	cp := e.shallowClone()
	cp.opts = opts
	return cp
}

func (e *Engine) shallowClone() *Engine {
	return &Engine{
		model:     e.model,
		manifest:  e.manifest,
		whitelist: e.whitelist,
		overrides: e.overrides,
		opts:      e.opts,
		loadMu:    e.loadMu,
	}
}

// Manifest returns the loaded model manifest, or nil if none was loaded.
func (e *Engine) Manifest() *Manifest {
	if e == nil || e.manifest == nil {
		return nil
	}
	return e.manifest.Load()
}

// Stats returns counts for the loaded model arenas and overlays.
func (e *Engine) Stats() Stats {
	if e == nil {
		return Stats{}
	}
	st := Stats{
		Whitelist: len(e.whitelist),
		Overrides: len(e.overrides),
	}
	if m := e.model.Load(); m != nil {
		st.ValidWords = m.words.Len()
		st.Unigrams = m.unigramCnt
		if m.deletes != nil {
			st.DeleteKeys = m.deletes.keys
		}
	}
	if man := e.manifest.Load(); man != nil {
		st.ModelVersion = man.ModelVersion
	}
	return st
}

func (e *Engine) isValidWord(norm string) bool {
	if e == nil || e.model == nil {
		return false
	}
	m := e.model.Load()
	if m == nil || m.words == nil {
		return false
	}
	id, _, ok := m.words.lookup(norm)
	return ok && id != 0
}

// Fix repairs keyboard layout errors and spelling typos using the engine's default Options.
func (e *Engine) Fix(text string) string {
	return e.CheckWithOptions(text, e.opts).Corrected
}

// FixWithOptions repairs text using explicit Options.
func (e *Engine) FixWithOptions(text string, opts Options) string {
	return e.CheckWithOptions(text, opts).Corrected
}

// FixLayout runs only EN↔RU keyboard layout detection and repair without typo editing.
func (e *Engine) FixLayout(text string) string {
	opts := e.opts
	opts.DisableLayout = false
	opts.DisableTypos = true
	return e.CheckWithOptions(text, opts).Corrected
}

// Check analyzes text and returns structured corrections plus the repaired string.
func (e *Engine) Check(text string) Result {
	return e.CheckWithOptions(text, e.opts)
}

// CheckWithOptions analyzes text with explicit Options and returns structured corrections.
func (e *Engine) CheckWithOptions(text string, opts Options) Result {
	if text == "" {
		return Result{}
	}
	tokens := tokenize(text)
	if len(tokens) == 0 {
		return Result{Original: text, Corrected: text}
	}

	// Pass 1: Evaluate keyboard layout candidates across tokens
	layoutDecs := make([]layoutDecision, len(tokens))
	strongLayoutCount := 0
	strongRealLatinCount := 0

	if !opts.DisableLayout && !opts.IgnoreLatin {
		for i, tok := range tokens {
			if tok.Kind != tokWord || !isAllASCII(tok.Text) || hasDigit(tok.Text) {
				continue
			}
			dec := e.evaluateLayoutToken(tok, opts)
			layoutDecs[i] = dec
			if dec.strong {
				strongLayoutCount++
			} else if !dec.ambiguous && isPureLatinWord(tok.Text) && len(tok.Text) >= 3 {
				low := strings.ToLower(tok.Text)
				if _, isProt := protectedLatinWords[low]; isProt || looksLikeEnglishOrBrand(low) {
					strongRealLatinCount++
				}
			}
		}

		// Pass 2: Promote short/ambiguous layout tokens ("d"->"в", "yf"->"на", "yt"->"не", "z"->"я")
		// when the phrase clearly contains EN->RU layout text and no real English/brand words.
		if !opts.ByWords && strongLayoutCount > 0 && strongRealLatinCount == 0 {
			for i := range layoutDecs {
				if layoutDecs[i].ambiguous && !layoutDecs[i].convert {
					layoutDecs[i].convert = true
					layoutDecs[i].confidence = 0.85
				}
			}
		}
	}

	model := (*unigramModel)(nil)
	if e != nil && e.model != nil {
		model = e.model.Load()
	}

	var corrections []Correction
	var prevNormWord string
	var prevEndByte int

	for i, tok := range tokens {
		// 1. Deterministic user overrides (highest priority)
		norm := normalizeKey(tok.Text)
		if e != nil && len(e.overrides) > 0 {
			if repl, ok := e.overrides[norm]; ok {
				styled := preserveCase(tok.Text, repl)
				if styled != tok.Text {
					corrections = append(corrections, Correction{
						Code:       ErrorUnknownWord,
						Kind:       KindOverride,
						Pos:        tok.RunePos,
						Row:        tok.Row,
						Col:        tok.Col,
						Len:        tok.RuneLen,
						ByteStart:  tok.ByteStart,
						ByteEnd:    tok.ByteEnd,
						Word:       tok.Text,
						Corrected:  styled,
						Confidence: 1.0,
						Candidates: []string{styled},
					})
					prevNormWord = normalizeKey(styled)
					prevEndByte = tok.ByteEnd
					continue
				}
			}
		}

		// 2. Consecutive repeat-word detection ("я полетел на на Кипр")
		if opts.FindRepeatWords && tok.Kind == tokWord && norm != "" && norm == prevNormWord {
			// Ensure only whitespace separates the two identical words (no punctuation break)
			between := text[prevEndByte:tok.ByteStart]
			if strings.TrimSpace(between) == "" {
				corrections = append(corrections, Correction{
					Code:       ErrorRepeatWord,
					Kind:       KindRepeat,
					Pos:        tok.RunePos,
					Row:        tok.Row,
					Col:        tok.Col,
					Len:        tok.RuneLen,
					ByteStart:  tok.ByteStart,
					ByteEnd:    tok.ByteEnd,
					Word:       tok.Text,
					Corrected:  tok.Text, // highlight without silently deleting by default
					Confidence: 1.0,
					Candidates: nil,
				})
				prevNormWord = norm
				prevEndByte = tok.ByteEnd
				continue
			}
		}

		// 3. EN -> RU keyboard layout fix
		if dec := layoutDecs[i]; dec.convert {
			actualLen := dec.trimmedEnd
			if actualLen <= 0 || actualLen > len(tok.Text) {
				actualLen = len(tok.Text)
			}
			origSub := tok.Text[:actualLen]
			fixed := dec.converted

			// If a layout-converted Cyrillic word ALSO has a typo and model is loaded, refine it!
			if !opts.DisableTypos && model != nil && !e.isValidWord(normalizeKey(fixed)) {
				if cands, conf := model.suggestTypo(fixed, opts); len(cands) > 0 && conf >= 0.78 {
					fixed = preserveCase(fixed, cands[0].Word)
				}
			}

			corrections = append(corrections, Correction{
				Code:       ErrorUnknownWord,
				Kind:       KindLayout,
				Pos:        tok.RunePos,
				Row:        tok.Row,
				Col:        tok.Col,
				Len:        len([]rune(origSub)),
				ByteStart:  tok.ByteStart,
				ByteEnd:    tok.ByteStart + actualLen,
				Word:       origSub,
				Corrected:  fixed,
				Confidence: dec.confidence,
				Candidates: []string{fixed},
			})
			prevNormWord = normalizeKey(fixed)
			prevEndByte = tok.ByteEnd
			continue
		}

		// 4. Zero-Harm guardrails before typo editing
		if opts.DisableTypos || model == nil {
			prevNormWord = norm
			prevEndByte = tok.ByteEnd
			continue
		}
		if e.isProtected(tok, opts) != protectNone {
			prevNormWord = norm
			prevEndByte = tok.ByteEnd
			continue
		}
		if !isPureCyrillicWord(tok.Text) {
			prevNormWord = norm
			prevEndByte = tok.ByteEnd
			continue
		}

		// 5. Flat-arena SymSpell + Noisy Channel typo correction
		cands, conf := model.suggestTypo(tok.Text, opts)
		if len(cands) > 0 {
			topStyled := preserveCase(tok.Text, cands[0].Word)
			if topStyled != tok.Text {
				sList := make([]string, len(cands))
				for ci, c := range cands {
					sList[ci] = preserveCase(tok.Text, c.Word)
				}
				corrections = append(corrections, Correction{
					Code:       ErrorUnknownWord,
					Kind:       KindTypo,
					Pos:        tok.RunePos,
					Row:        tok.Row,
					Col:        tok.Col,
					Len:        tok.RuneLen,
					ByteStart:  tok.ByteStart,
					ByteEnd:    tok.ByteEnd,
					Word:       tok.Text,
					Corrected:  topStyled,
					Confidence: conf,
					Candidates: sList,
					Details:    cands,
				})
				prevNormWord = normalizeKey(topStyled)
				prevEndByte = tok.ByteEnd
				continue
			}
		}

		prevNormWord = norm
		prevEndByte = tok.ByteEnd
	}

	if len(corrections) == 0 {
		return Result{Original: text, Corrected: text}
	}

	// Reconstruct Corrected string losslessly using byte spans
	var b strings.Builder
	b.Grow(len(text) + 32)
	cursor := 0
	changed := false
	for _, c := range corrections {
		if c.Kind == KindRepeat || c.Corrected == c.Word {
			continue
		}
		if c.ByteStart < cursor || c.ByteEnd > len(text) {
			continue
		}
		b.WriteString(text[cursor:c.ByteStart])
		b.WriteString(c.Corrected)
		cursor = c.ByteEnd
		changed = true
	}
	b.WriteString(text[cursor:])
	corrected := text
	if changed {
		corrected = b.String()
	}

	return Result{
		Original:    text,
		Corrected:   corrected,
		Changed:     changed,
		Corrections: corrections,
	}
}

// FixBatch processes a slice of texts concurrently across workers goroutines.
// If workers <= 0, defaults to 1 for small batches and 4 for larger batches.
func (e *Engine) FixBatch(texts []string, workers int) []string {
	n := len(texts)
	out := make([]string, n)
	if n == 0 {
		return out
	}
	if workers <= 0 {
		if n < 256 {
			workers = 1
		} else {
			workers = 4
		}
	}
	if workers == 1 || n < 64 {
		for i, t := range texts {
			out[i] = e.Fix(t)
		}
		return out
	}
	if workers > n {
		workers = n
	}

	var wg sync.WaitGroup
	chunk := (n + workers - 1) / workers
	for w := 0; w < workers; w++ {
		start := w * chunk
		if start >= n {
			break
		}
		end := start + chunk
		if end > n {
			end = n
		}
		wg.Add(1)
		go func(s, en int) {
			defer wg.Done()
			for i := s; i < en; i++ {
				out[i] = e.Fix(texts[i])
			}
		}(start, end)
	}
	wg.Wait()
	return out
}
