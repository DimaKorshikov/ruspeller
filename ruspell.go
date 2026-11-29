package ruspell

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
)

// ErrEmptyModelSource is returned by Load / LoadFS / LoadMemory when the source
// contains no recognized ruspell model files. Use New() for layout/guardrails-only mode.
var ErrEmptyModelSource = errors.New("ruspell: no recognized model files found")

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
	loadMu    *sync.Mutex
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
	e.model.Store(buildUnigramModel(unigrams, validOnly))
	return e
}

// Load loads a model directory (manifest.json, unigrams.tsv[.gz], valid_words.tsv[.gz],
// whitelist.tsv, overrides.tsv) from disk. Returns an error if dir does not exist,
// is not a directory, contains no recognized model files, or fails manifest validation.
func Load(dir string, opts ...Options) (*Engine, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("ruspell: load %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("ruspell: load %q: not a directory", dir)
	}
	return LoadFS(os.DirFS(dir), opts...)
}

// LoadMemory loads model tables from an in-memory map of filename -> bytes
// (ideal for browser WebAssembly thin profile and tests).
func LoadMemory(files map[string][]byte, opts ...Options) (*Engine, error) {
	return LoadFS(NewMemoryFS(files), opts...)
}

// LoadFS loads model files from any fs.FS with strict manifest validation (schema_version,
// engine_min_version, declared files, SHA-256 checksums, and entry counts).
func LoadFS(fsys fs.FS, opts ...Options) (*Engine, error) {
	if fsys == nil {
		return nil, ErrEmptyModelSource
	}
	e := New(opts...)

	var manifest *Manifest
	loadedAny := false

	if raw, err := fs.ReadFile(fsys, "manifest.json"); err == nil {
		m, err := parseAndValidateManifest(raw)
		if err != nil {
			return nil, err
		}
		manifest = m
		loadedAny = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("ruspell: read manifest.json: %w", err)
	}

	readDeclaredOrFallback := func(key string, fallbacks []string) (string, []byte, bool, error) {
		if manifest != nil && len(manifest.Files) > 0 {
			fname, declared := manifest.Files[key]
			if !declared {
				return "", nil, false, nil
			}
			raw, err := fs.ReadFile(fsys, fname)
			if err != nil {
				return "", nil, false, fmt.Errorf("ruspell: manifest file %q (%s): %w", key, fname, err)
			}
			if err := verifyManifestSHA256(manifest, fname, raw); err != nil {
				return "", nil, false, err
			}
			return fname, raw, true, nil
		}
		for _, fname := range fallbacks {
			raw, err := fs.ReadFile(fsys, fname)
			if err == nil {
				if manifest != nil {
					if err := verifyManifestSHA256(manifest, fname, raw); err != nil {
						return "", nil, false, err
					}
				}
				return fname, raw, true, nil
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return "", nil, false, fmt.Errorf("ruspell: read %s: %w", fname, err)
			}
		}
		return "", nil, false, nil
	}

	// Verify any additional SHA-256 entries declared in manifest even if keyed differently.
	if manifest != nil && len(manifest.Files) > 0 {
		for key, fname := range manifest.Files {
			switch key {
			case "unigrams", "valid_words", "whitelist", "overrides":
			default:
				raw, err := fs.ReadFile(fsys, fname)
				if err != nil {
					return nil, fmt.Errorf("ruspell: manifest file %q (%s): %w", key, fname, err)
				}
				if err := verifyManifestSHA256(manifest, fname, raw); err != nil {
					return nil, err
				}
			}
		}
	}

	var unigrams map[string]uint32
	if fname, raw, ok, err := readDeclaredOrFallback("unigrams", []string{"unigrams.tsv.gz", "unigrams.tsv"}); err != nil {
		return nil, err
	} else if ok {
		u, rawCnt, err := parseUnigramsTSV(raw)
		if err != nil {
			return nil, fmt.Errorf("ruspell: parse %s: %w", fname, err)
		}
		if err := verifyManifestCount(manifest, "unigrams", rawCnt, len(u)); err != nil {
			return nil, err
		}
		unigrams = u
		loadedAny = true
	}

	var validSet *compactValidSet
	if fname, raw, ok, err := readDeclaredOrFallback("valid_words", []string{"valid_words.fc.gz", "valid_words.fc", "valid_words.tsv.gz", "valid_words.tsv"}); err != nil {
		return nil, err
	} else if ok {
		vs, vCnt, err := parseValidSetFromBytes(raw, fname)
		if err != nil {
			return nil, fmt.Errorf("ruspell: parse %s: %w", fname, err)
		}
		if err := verifyManifestCount(manifest, "valid_words", vCnt, vCnt); err != nil {
			return nil, err
		}
		validSet = vs
		loadedAny = true
	}

	if fname, raw, ok, err := readDeclaredOrFallback("whitelist", []string{"whitelist.tsv.gz", "whitelist.tsv"}); err != nil {
		return nil, err
	} else if ok {
		wl, err := parseWordList(raw)
		if err != nil {
			return nil, fmt.Errorf("ruspell: parse %s: %w", fname, err)
		}
		if err := verifyManifestCount(manifest, "whitelist", len(wl), len(wl)); err != nil {
			return nil, err
		}
		e = e.WithWhitelist(wl...)
		loadedAny = true
	}

	if fname, raw, ok, err := readDeclaredOrFallback("overrides", []string{"overrides.tsv.gz", "overrides.tsv"}); err != nil {
		return nil, err
	} else if ok {
		ov, err := parseOverridesTSV(raw)
		if err != nil {
			return nil, fmt.Errorf("ruspell: parse %s: %w", fname, err)
		}
		if err := verifyManifestCount(manifest, "overrides", len(ov), len(ov)); err != nil {
			return nil, err
		}
		e = e.WithOverrides(ov)
		loadedAny = true
	}

	if !loadedAny {
		return nil, ErrEmptyModelSource
	}

	if manifest != nil {
		e.manifest.Store(manifest)
	}
	if len(unigrams) > 0 || validSet != nil {
		e.model.Store(buildUnigramModelWithValidSet(unigrams, validSet))
		if len(unigrams) > 5000 || (validSet != nil && validSet.Len() > 10000) {
			unigrams = nil
			runtime.GC()
			debug.FreeOSMemory()
		}
	}

	return e, nil
}

// LoadTable atomically loads or updates a named model table in-place across the engine
// and all zero-copy clones sharing its arena. On any parse/validation error, the previous
// consistent model snapshot remains untouched.
//
// Supported names: "manifest.json", "unigrams.tsv", "unigrams.tsv.gz",
// "valid_words.fc", "valid_words.fc.gz", "valid_words.tsv", "valid_words.tsv.gz".
func (e *Engine) LoadTable(name string, data []byte) error {
	if e == nil {
		return errors.New("ruspell: nil engine")
	}
	base := path.Base(name)
	e.loadMu.Lock()
	defer e.loadMu.Unlock()

	curManifest := e.manifest.Load()
	switch base {
	case "manifest.json":
		m, err := parseAndValidateManifest(data)
		if err != nil {
			return err
		}
		e.manifest.Store(m)
		return nil
	case "unigrams.tsv", "unigrams.tsv.gz":
		if curManifest != nil {
			if err := verifyManifestSHA256(curManifest, base, data); err != nil {
				return err
			}
		}
		u, rawCnt, err := parseUnigramsTSV(data)
		if err != nil {
			return fmt.Errorf("ruspell: parse %s: %w", base, err)
		}
		if curManifest != nil {
			if err := verifyManifestCount(curManifest, "unigrams", rawCnt, len(u)); err != nil {
				return err
			}
		}
		var existingValidSet *compactValidSet
		if cur := e.model.Load(); cur != nil {
			existingValidSet = cur.validSet
		}
		e.model.Store(buildUnigramModelWithValidSet(u, existingValidSet))
		return nil
	case "valid_words.fc", "valid_words.fc.gz", "valid_words.tsv", "valid_words.tsv.gz":
		if curManifest != nil {
			if err := verifyManifestSHA256(curManifest, base, data); err != nil {
				return err
			}
		}
		vs, vCnt, err := parseValidSetFromBytes(data, base)
		if err != nil {
			return fmt.Errorf("ruspell: parse %s: %w", base, err)
		}
		if curManifest != nil {
			if err := verifyManifestCount(curManifest, "valid_words", vCnt, vCnt); err != nil {
				return err
			}
		}
		// Reuse existing unigram table & SymSpell delete index in O(1) without rebuilding!
		cur := e.model.Load()
		if cur != nil {
			e.model.Store(&unigramModel{
				words:      cur.words,
				deletes:    cur.deletes,
				validSet:   vs,
				unigramCnt: cur.unigramCnt,
				maxFreq:    cur.maxFreq,
			})
		} else {
			e.model.Store(&unigramModel{validSet: vs})
		}
		return nil
	default:
		return fmt.Errorf("ruspell: unknown table %q", name)
	}
}

func parseAndValidateManifest(raw []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("ruspell: parse manifest.json: %w", err)
	}
	if m.SchemaVersion < 1 || m.SchemaVersion > ModelSchemaVersion {
		return nil, fmt.Errorf("ruspell: unsupported model schema_version %d (engine supports 1..%d)",
			m.SchemaVersion, ModelSchemaVersion)
	}
	if m.EngineMinVersion != "" {
		ok, err := engineSatisfiesMinVersion(Version, m.EngineMinVersion)
		if err != nil {
			return nil, fmt.Errorf("ruspell: invalid manifest engine_min_version %q: %w", m.EngineMinVersion, err)
		}
		if !ok {
			return nil, fmt.Errorf("ruspell: model requires engine >= %s, current engine is %s",
				m.EngineMinVersion, Version)
		}
	}
	return &m, nil
}

func verifyManifestSHA256(m *Manifest, fname string, raw []byte) error {
	if m == nil || len(m.SHA256) == 0 {
		return nil
	}
	expected, ok := m.SHA256[fname]
	if !ok {
		return nil
	}
	sum := sha256.Sum256(raw)
	actual := hex.EncodeToString(sum[:])
	if !strings.EqualFold(actual, expected) {
		return fmt.Errorf("ruspell: sha256 mismatch for %s: expected %s, got %s", fname, expected, actual)
	}
	return nil
}

func verifyManifestCount(m *Manifest, key string, rawCount, uniqueCount int) error {
	if m == nil || len(m.Counts) == 0 {
		return nil
	}
	expected, ok := m.Counts[key]
	if !ok {
		return nil
	}
	if expected != rawCount && expected != uniqueCount {
		return fmt.Errorf("ruspell: manifest count mismatch for %q: expected %d, got %d (unique %d)",
			key, expected, rawCount, uniqueCount)
	}
	return nil
}

func parseSemVerCore(v string) (int, int, int, error) {
	core, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(v), "v"), "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("invalid semver %q", v)
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, 0, err
	}
	min, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, 0, err
	}
	pat, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, 0, 0, err
	}
	return maj, min, pat, nil
}

func engineSatisfiesMinVersion(engineVer, minVer string) (bool, error) {
	emaj, emin, epat, err := parseSemVerCore(engineVer)
	if err != nil {
		return false, err
	}
	mmaj, mmin, mpat, err := parseSemVerCore(minVer)
	if err != nil {
		return false, err
	}
	if emaj != mmaj {
		return emaj > mmaj, nil
	}
	if emin != mmin {
		return emin > mmin, nil
	}
	return epat >= mpat, nil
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
		st.ValidWords = m.totalValidCount()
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
	return m != nil && m.isValid(norm)
}

// Fix repairs keyboard layout errors and spelling typos using the engine's default Options.
func (e *Engine) Fix(text string) string {
	return e.CheckWithOptions(text, e.opts).Corrected
}

// FixWithOptions repairs text using explicit Options.
func (e *Engine) FixWithOptions(text string, opts Options) string {
	return e.CheckWithOptions(text, opts).Corrected
}

// FixLayout runs only EN↔RU keyboard layout detection and repair without typo editing
// or spelling overrides.
func (e *Engine) FixLayout(text string) string {
	opts := e.opts
	opts.DisableLayout = false
	opts.DisableTypos = true
	opts.DisableOverrides = true
	return e.CheckWithOptions(text, opts).Corrected
}

// Check analyzes text and returns structured corrections plus the repaired string.
func (e *Engine) Check(text string) Result {
	return e.CheckWithOptions(text, e.opts)
}

// hasClauseBoundary returns true when the text between two adjacent tokens crosses
// a newline or sentence/clause separator so layout context never leaks across lines.
func hasClauseBoundary(gap string) bool {
	for i := 0; i < len(gap); i++ {
		switch gap[i] {
		case '\n', '\r', '.', '!', '?', ';', ':', '(', ')', '[', ']':
			return true
		}
	}
	return strings.Contains(gap, "—") || strings.Contains(gap, "–")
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

	textHasLower := false
	for _, r := range text {
		if unicode.IsLower(r) {
			textHasLower = true
			break
		}
	}

	// Pass 1 & Pass 2: Evaluate keyboard layout candidates within local sentence/line clauses
	layoutDecs := make([]layoutDecision, len(tokens))
	if !opts.DisableLayout {
		// Segment token indices into local clauses broken by newlines/sentence boundaries
		clauseStart := 0
		for clauseStart < len(tokens) {
			clauseEnd := clauseStart + 1
			for clauseEnd < len(tokens) {
				gap := text[tokens[clauseEnd-1].ByteEnd:tokens[clauseEnd].ByteStart]
				// Also check if the previous token itself ended with sentence punct (e.g. "ghbdtn.")
				prevTxt := tokens[clauseEnd-1].Text
				prevHasSentEnd := len(prevTxt) > 0 && (prevTxt[len(prevTxt)-1] == '.' || prevTxt[len(prevTxt)-1] == '!' || prevTxt[len(prevTxt)-1] == '?')
				if hasClauseBoundary(gap) || prevHasSentEnd {
					break
				}
				clauseEnd++
			}

			strongENToRU := 0
			strongRealLatin := 0
			for i := clauseStart; i < clauseEnd; i++ {
				tok := tokens[i]
				if tok.Kind != tokWord || hasDigit(tok.Text) {
					continue
				}
				if !opts.IgnoreLatin && isAllASCII(tok.Text) {
					dec := e.evaluateLayoutToken(tok, opts, textHasLower)
					layoutDecs[i] = dec
					if dec.strong {
						strongENToRU++
					} else if !dec.ambiguous && isPureLatinWord(tok.Text) && len(tok.Text) >= 3 {
						low := strings.ToLower(tok.Text)
						if _, isProt := protectedLatinWords[low]; isProt || looksLikeEnglishOrBrand(low) {
							strongRealLatin++
						}
					}
				} else if !opts.DisableRUToENLayout && isPureCyrillicWord(tok.Text) {
					if dec := e.evaluateRUToENLayoutToken(tok, opts); dec.convert {
						layoutDecs[i] = dec
					}
				}
			}

			// Pass 2 (strictly scoped to this clause & local neighbors within distance <= 2):
			// promote short ambiguous EN->RU tokens ("d"->"в", "yf"->"на", "z"->"я")
			// only when surrounded by strong EN->RU words and NOT preceded by a Cyrillic word
			// (protects "ось z", "пункт b", "витамин c").
			if !opts.ByWords && !opts.IgnoreLatin && strongENToRU > 0 && strongRealLatin == 0 {
				for i := clauseStart; i < clauseEnd; i++ {
					if !layoutDecs[i].ambiguous || layoutDecs[i].convert {
						continue
					}
					// If immediately preceded by a Cyrillic word (e.g. "ось z"), never convert!
					if i > clauseStart && hasCyrillic(tokens[i-1].Text) {
						continue
					}
					nearStrong := false
					for j := i - 2; j <= i+2; j++ {
						if j >= clauseStart && j < clauseEnd && j != i && layoutDecs[j].strong && isAllASCII(tokens[j].Text) {
							nearStrong = true
							break
						}
					}
					if nearStrong {
						layoutDecs[i].convert = true
						layoutDecs[i].confidence = 0.85
					}
				}
			}

			clauseStart = clauseEnd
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
		norm := normalizeKey(tok.Text)
		atSentenceStart := i == 0
		if i > 0 {
			gap := text[tokens[i-1].ByteEnd:tok.ByteStart]
			prevTxt := tokens[i-1].Text
			prevEndedSent := len(prevTxt) > 0 && (prevTxt[len(prevTxt)-1] == '.' || prevTxt[len(prevTxt)-1] == '!' || prevTxt[len(prevTxt)-1] == '?')
			if prevEndedSent || hasClauseBoundary(gap) || strings.ContainsAny(gap, "«\"„“") {
				atSentenceStart = true
			}
		}

		// 1. Deterministic user overrides (highest priority, skipped during FixLayout)
		if !opts.DisableOverrides && e != nil && len(e.overrides) > 0 {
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
					Corrected:  tok.Text,
					Confidence: 1.0,
					Candidates: nil,
				})
				prevNormWord = norm
				prevEndByte = tok.ByteEnd
				continue
			}
		}

		// 3. EN <-> RU keyboard layout fix
		if dec := layoutDecs[i]; dec.convert {
			actualLen := dec.trimmedEnd
			if actualLen <= 0 || actualLen > len(tok.Text) {
				actualLen = len(tok.Text)
			}
			origSub := tok.Text[:actualLen]
			fixed := dec.converted

			// If EN->RU converted Cyrillic word ALSO has a typo and model is loaded, refine it!
			if !opts.DisableTypos && model != nil && isPureCyrillicWord(fixed) && !e.isValidWord(normalizeKey(fixed)) {
				if cands, conf, tied := model.suggestTypo(fixed, opts); len(cands) > 0 && conf >= 0.78 && !(opts.Profile == ProfileSafe && tied) {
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
		// Zero-Harm orthographic case guards:
		// 1) Mixed internal case ("опереЖУ", "МакБук") — stylistic stress or CamelCase name
		if hasMixedInternalCase(tok.Text) {
			prevNormWord = norm
			prevEndByte = tok.ByteEnd
			continue
		}
		// 2) Mid-sentence TitleCase word in ProfileSafe — proper noun / surname / brand
		if opts.Profile == ProfileSafe && !atSentenceStart && isTitleCaseWord(tok.Text) {
			prevNormWord = norm
			prevEndByte = tok.ByteEnd
			continue
		}
		// 3) Short ALL-CAPS acronym (2..5 runes) inside normal mixed-case text ("РГБ", "МФЦ", "ФНС")
		if opts.Profile == ProfileSafe && textHasLower && isAllUpperLetters(tok.Text) && tok.RuneLen <= 5 {
			prevNormWord = norm
			prevEndByte = tok.ByteEnd
			continue
		}

		// 5. Flat-arena SymSpell + Noisy Channel typo correction
		cands, conf, tied := model.suggestTypo(tok.Text, opts)
		if len(cands) > 0 {
			sList := make([]string, len(cands))
			for ci, c := range cands {
				sList[ci] = preserveCase(tok.Text, c.Word)
			}
			// Zero-Harm tie policy: in ProfileSafe, exact tie between top-2 candidates
			// reports deterministic suggestions without auto-mutating the text.
			topStyled := tok.Text
			if !(opts.Profile == ProfileSafe && tied) {
				topStyled = sList[0]
			}
			if topStyled != tok.Text || tied {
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
