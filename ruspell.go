package ruspell

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

// ErrEmptyModelSource is returned by Load / LoadFS / LoadMemory when the source
// contains no recognized ruspell model files. Use New() for layout/guardrails-only mode.
var ErrEmptyModelSource = errors.New("ruspell: no recognized model files found")

// engineSnapshot binds the active model arenas and their matching manifest into one
// immutable atomic snapshot so concurrent reads never observe a torn (model, manifest) pair.
type engineSnapshot struct {
	model    *unigramModel
	manifest *Manifest
}

// loaderState serializes LoadTable mutations across zero-copy clones and holds a staged
// manifest bundle until all its declared tables are verified and atomically published.
type loaderState struct {
	mu              sync.Mutex
	pendingManifest *Manifest
	pendingUnigrams map[string]uint32
	pendingValidSet *compactValidSet
	pendingBigrams  *compactBigramTable
	pendingLoaded   map[string]bool
}

// Engine is a concurrency-safe Russian spellchecker, EN↔RU keyboard layout fixer,
// and Zero-Harm guardrail engine.
//
// Heavy model arenas and manifests are stored immutably behind a single atomic snapshot
// pointer shared across zero-copy clones created via WithWhitelist, WithOverrides, and WithOptions.
type Engine struct {
	snap      *atomic.Pointer[engineSnapshot]
	whitelist map[string]struct{}
	overrides map[string]string
	opts      Options
	loader    *loaderState
}

// New creates an Engine ready immediately for Zero-Harm guardrails, EN↔RU layout fixing,
// repeat-word detection, and custom whitelists/overrides without requiring disk files.
func New(opts ...Options) *Engine {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	return &Engine{
		snap:   &atomic.Pointer[engineSnapshot]{},
		opts:   o,
		loader: &loaderState{},
	}
}

// NewWithUnigrams builds an Engine directly from in-memory unigram frequencies
// and optional valid-only dictionary words.
func NewWithUnigrams(unigrams map[string]uint32, validOnly []string, opts ...Options) *Engine {
	e := New(opts...)
	e.snap.Store(&engineSnapshot{model: buildUnigramModel(unigrams, validOnly)})
	return e
}

func readFSFileLimited(fsys fs.FS, name string, maxBytes int) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > int64(maxBytes) {
		return nil, fmt.Errorf("%w: file %q size %d > %d bytes", ErrModelLimitExceeded, name, info.Size(), maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("%w: file %q exceeds %d bytes", ErrModelLimitExceeded, name, maxBytes)
	}
	return data, nil
}

// Load loads a model directory (manifest.json, unigrams.tsv[.gz], valid_words.fc[.gz],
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
// (ideal for browser WebAssembly thin profile and tests), enforcing resource budgets
// before copying inputs into MemoryFS.
func LoadMemory(files map[string][]byte, opts ...Options) (*Engine, error) {
	if len(files) == 0 {
		return nil, ErrEmptyModelSource
	}
	limits := activeLoadLimits
	maxTotalBytes := int64(limits.maxCompressedBytes) * 2
	var totalBytes int64
	// Pre-validate individual and cumulative payload sizes BEFORE NewMemoryFS copies any buffers!
	for name, data := range files {
		clean := path.Clean(name)
		if clean == "manifest.json" {
			if len(data) > limits.maxManifestBytes {
				return nil, fmt.Errorf("%w: manifest.json size %d > %d bytes", ErrModelLimitExceeded, len(data), limits.maxManifestBytes)
			}
		} else if len(data) > limits.maxCompressedBytes {
			return nil, fmt.Errorf("%w: file %q size %d > %d bytes", ErrModelLimitExceeded, name, len(data), limits.maxCompressedBytes)
		}
		totalBytes += int64(len(data))
		if totalBytes > maxTotalBytes {
			return nil, fmt.Errorf("%w: cumulative LoadMemory payload %d > %d bytes", ErrModelLimitExceeded, totalBytes, maxTotalBytes)
		}
	}
	return LoadFS(NewMemoryFS(files), opts...)
}

// LoadFS loads model files from any fs.FS with strict manifest validation (schema_version,
// engine_min_version, declared files, SHA-256 checksums, entry counts, and resource limits).
// Loading plain tables without manifest.json remains supported for backwards compatibility.
func LoadFS(fsys fs.FS, opts ...Options) (*Engine, error) {
	if fsys == nil {
		return nil, ErrEmptyModelSource
	}
	limits := activeLoadLimits
	e := New(opts...)

	var manifest *Manifest
	loadedAny := false

	if raw, err := readFSFileLimited(fsys, "manifest.json", limits.maxManifestBytes); err == nil {
		m, err := parseAndValidateManifest(raw)
		if err != nil {
			return nil, err
		}
		manifest = m
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("ruspell: read manifest.json: %w", err)
	}

	readDeclaredOrFallback := func(key string, fallbacks []string) (string, []byte, bool, error) {
		if manifest != nil {
			fname, declared := manifest.Files[key]
			if !declared {
				return "", nil, false, nil
			}
			raw, err := readFSFileLimited(fsys, fname, limits.maxCompressedBytes)
			if err != nil {
				return "", nil, false, fmt.Errorf("ruspell: manifest file %q (%s): %w", key, fname, err)
			}
			if err := verifyManifestSHA256(manifest, fname, raw, true); err != nil {
				return "", nil, false, err
			}
			return fname, raw, true, nil
		}
		for _, fname := range fallbacks {
			raw, err := readFSFileLimited(fsys, fname, limits.maxCompressedBytes)
			if err == nil {
				return fname, raw, true, nil
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return "", nil, false, fmt.Errorf("ruspell: read %s: %w", fname, err)
			}
		}
		return "", nil, false, nil
	}

	// Verify any additional SHA-256 entries declared in manifest even if keyed differently.
	if manifest != nil {
		for key, fname := range manifest.Files {
			switch key {
			case "unigrams", "valid_words", "bigrams", "whitelist", "overrides":
			default:
				raw, err := readFSFileLimited(fsys, fname, limits.maxCompressedBytes)
				if err != nil {
					return nil, fmt.Errorf("ruspell: manifest file %q (%s): %w", key, fname, err)
				}
				if err := verifyManifestSHA256(manifest, fname, raw, true); err != nil {
					return nil, err
				}
			}
		}
	}

	var unigrams map[string]uint32
	if fname, raw, ok, err := readDeclaredOrFallback("unigrams", []string{"unigrams.tsv.gz", "unigrams.tsv"}); err != nil {
		return nil, err
	} else if ok {
		maxEnt := limits.maxUnigramEntries
		if manifest != nil {
			if exp, has := manifest.Counts["unigrams"]; has && exp >= 0 && exp < maxEnt {
				maxEnt = exp + 1
			}
		}
		u, rawCnt, err := parseUnigramsTSV(raw, maxEnt, limits)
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
		maxEnt := limits.maxValidWordEntries
		if manifest != nil {
			if exp, has := manifest.Counts["valid_words"]; has && exp >= 0 && exp < maxEnt {
				maxEnt = exp + 1
			}
		}
		vs, vRawCnt, vUniqueCnt, err := parseValidSetFromBytes(raw, fname, maxEnt, limits)
		if err != nil {
			return nil, fmt.Errorf("ruspell: parse %s: %w", fname, err)
		}
		if err := verifyManifestCount(manifest, "valid_words", vRawCnt, vUniqueCnt); err != nil {
			return nil, err
		}
		validSet = vs
		loadedAny = true
	}

	var bigramTable *compactBigramTable
	if fname, raw, ok, err := readDeclaredOrFallback("bigrams", []string{"bigrams.tsv.gz", "bigrams.tsv"}); err != nil {
		return nil, err
	} else if ok {
		maxEnt := limits.maxBigramEntries
		if manifest != nil {
			if exp, has := manifest.Counts["bigrams"]; has && exp >= 0 && exp < maxEnt {
				maxEnt = exp + 1
			}
		}
		bt, bRawCnt, bUniqueCnt, err := parseBigramTable(raw, maxEnt, limits)
		if err != nil {
			return nil, fmt.Errorf("ruspell: parse %s: %w", fname, err)
		}
		if err := verifyManifestCount(manifest, "bigrams", bRawCnt, bUniqueCnt); err != nil {
			return nil, err
		}
		bigramTable = bt
		loadedAny = true
	}

	if fname, raw, ok, err := readDeclaredOrFallback("whitelist", []string{"whitelist.tsv.gz", "whitelist.tsv"}); err != nil {
		return nil, err
	} else if ok {
		maxEnt := limits.maxListEntries
		if manifest != nil {
			if exp, has := manifest.Counts["whitelist"]; has && exp >= 0 && exp < maxEnt {
				maxEnt = exp + 1
			}
		}
		wl, err := parseWordList(raw, maxEnt, limits)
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
		maxEnt := limits.maxListEntries
		if manifest != nil {
			if exp, has := manifest.Counts["overrides"]; has && exp >= 0 && exp < maxEnt {
				maxEnt = exp + 1
			}
		}
		ov, err := parseOverridesTSV(raw, maxEnt, limits)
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

	var builtModel *unigramModel
	if len(unigrams) > 0 || validSet != nil || bigramTable != nil {
		var err error
		if len(unigrams) > 0 || validSet != nil {
			builtModel, err = buildUnigramModelWithValidSetChecked(unigrams, validSet, limits)
			if err != nil {
				return nil, err
			}
			builtModel.bigrams = bigramTable
		} else {
			builtModel = &unigramModel{bigrams: bigramTable}
		}
		if manifest != nil {
			if _, declared := manifest.Files["unigrams"]; declared {
				if err := verifyManifestCount(manifest, "unigrams", builtModel.unigramCnt, builtModel.unigramCnt); err != nil {
					return nil, err
				}
			}
		}
		if len(unigrams) > 5000 || (validSet != nil && validSet.Len() > 10000) || (bigramTable != nil && bigramTable.Len() > 10000) {
			unigrams = nil
			runtime.GC()
			debug.FreeOSMemory()
		}
	}
	e.snap.Store(&engineSnapshot{
		model:    builtModel,
		manifest: cloneManifest(manifest),
	})

	return e, nil
}

// LoadTable atomically loads or updates a named model table in-place across the engine
// and all zero-copy clones sharing its arena. When manifest.json is passed via LoadTable,
// it is staged until all tables declared in that manifest are verified and loaded, then
// published atomically alongside the new model. On any parse/validation error, the previous
// consistent (model, manifest) snapshot remains completely untouched.
//
// Supported names: "manifest.json", "unigrams.tsv", "unigrams.tsv.gz",
// "valid_words.fc", "valid_words.fc.gz", "valid_words.tsv", "valid_words.tsv.gz",
// "bigrams.tsv", "bigrams.tsv.gz".
func (e *Engine) LoadTable(name string, data []byte) error {
	if e == nil {
		return errors.New("ruspell: nil engine")
	}
	limits := activeLoadLimits
	base := path.Base(name)
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()

	curSnap := e.snap.Load()
	var curModel *unigramModel
	var curManifest *Manifest
	if curSnap != nil {
		curModel = curSnap.model
		curManifest = curSnap.manifest
	}

	switch base {
	case "manifest.json":
		if len(data) > limits.maxManifestBytes {
			return fmt.Errorf("%w: manifest.json size %d > %d bytes", ErrModelLimitExceeded, len(data), limits.maxManifestBytes)
		}
		m, err := parseAndValidateManifest(data)
		if err != nil {
			return err
		}
		// Validate that every declared file in manifest.json is supported by LoadTable
		for key := range m.Files {
			if key != "unigrams" && key != "valid_words" && key != "bigrams" {
				return fmt.Errorf("ruspell: LoadTable staged manifest contains unsupported table key %q", key)
			}
		}
		e.loader.pendingManifest = m
		e.loader.pendingUnigrams = nil
		e.loader.pendingValidSet = nil
		e.loader.pendingBigrams = nil
		e.loader.pendingLoaded = make(map[string]bool, len(m.Files))
		return nil

	case "unigrams.tsv", "unigrams.tsv.gz":
		return e.loadTableLocked("unigrams", base, data, curModel, curManifest, limits)

	case "valid_words.fc", "valid_words.fc.gz", "valid_words.tsv", "valid_words.tsv.gz":
		return e.loadTableLocked("valid_words", base, data, curModel, curManifest, limits)

	case "bigrams.tsv", "bigrams.tsv.gz":
		return e.loadTableLocked("bigrams", base, data, curModel, curManifest, limits)

	default:
		return fmt.Errorf("ruspell: unknown table %q", name)
	}
}

func (e *Engine) loadTableLocked(key, base string, data []byte, curModel *unigramModel, curManifest *Manifest, limits modelLoadLimits) error {
	// Enforce compressed payload budget BEFORE hashing or parsing!
	if len(data) > limits.maxCompressedBytes {
		return fmt.Errorf("%w: table %s size %d > %d bytes", ErrModelLimitExceeded, base, len(data), limits.maxCompressedBytes)
	}

	// Case 1: Filling a staged manifest bundle atomically
	if pm := e.loader.pendingManifest; pm != nil {
		declaredFile, ok := pm.Files[key]
		if !ok {
			return fmt.Errorf("ruspell: table %q is not declared in staged manifest %s", key, pm.ModelVersion)
		}
		if declaredFile != base {
			return fmt.Errorf("ruspell: staged manifest expects %s for %q, got %s", declaredFile, key, base)
		}
		if err := verifyManifestSHA256(pm, base, data, true); err != nil {
			return err
		}
		switch key {
		case "unigrams":
			maxEnt := limits.maxUnigramEntries
			if exp, has := pm.Counts["unigrams"]; has && exp >= 0 && exp < maxEnt {
				maxEnt = exp + 1
			}
			u, rawCnt, err := parseUnigramsTSV(data, maxEnt, limits)
			if err != nil {
				return fmt.Errorf("ruspell: parse %s: %w", base, err)
			}
			if err := verifyManifestCount(pm, "unigrams", rawCnt, len(u)); err != nil {
				return err
			}
			e.loader.pendingUnigrams = u
			e.loader.pendingLoaded["unigrams"] = true
		case "valid_words":
			maxEnt := limits.maxValidWordEntries
			if exp, has := pm.Counts["valid_words"]; has && exp >= 0 && exp < maxEnt {
				maxEnt = exp + 1
			}
			vs, vRawCnt, vUniqueCnt, err := parseValidSetFromBytes(data, base, maxEnt, limits)
			if err != nil {
				return fmt.Errorf("ruspell: parse %s: %w", base, err)
			}
			if err := verifyManifestCount(pm, "valid_words", vRawCnt, vUniqueCnt); err != nil {
				return err
			}
			e.loader.pendingValidSet = vs
			e.loader.pendingLoaded["valid_words"] = true
		case "bigrams":
			maxEnt := limits.maxBigramEntries
			if exp, has := pm.Counts["bigrams"]; has && exp >= 0 && exp < maxEnt {
				maxEnt = exp + 1
			}
			bt, bRawCnt, bUniqueCnt, err := parseBigramTable(data, maxEnt, limits)
			if err != nil {
				return fmt.Errorf("ruspell: parse %s: %w", base, err)
			}
			if err := verifyManifestCount(pm, "bigrams", bRawCnt, bUniqueCnt); err != nil {
				return err
			}
			e.loader.pendingBigrams = bt
			e.loader.pendingLoaded["bigrams"] = true
		}

		// Commit atomically ONLY when every declared file in pendingManifest has been loaded
		if len(e.loader.pendingLoaded) == len(pm.Files) {
			var nextModel *unigramModel
			if e.loader.pendingUnigrams != nil {
				var err error
				nextModel, err = buildUnigramModelWithValidSetChecked(e.loader.pendingUnigrams, e.loader.pendingValidSet, limits)
				if err != nil {
					return err
				}
				if err := verifyManifestCount(pm, "unigrams", nextModel.unigramCnt, nextModel.unigramCnt); err != nil {
					return err
				}
				nextModel.bigrams = e.loader.pendingBigrams
			} else if e.loader.pendingValidSet != nil || e.loader.pendingBigrams != nil {
				nextModel = &unigramModel{
					validSet: e.loader.pendingValidSet,
					bigrams:  e.loader.pendingBigrams,
				}
			}
			e.snap.Store(&engineSnapshot{
				model:    nextModel,
				manifest: cloneManifest(pm),
			})
			e.loader.pendingManifest = nil
			e.loader.pendingUnigrams = nil
			e.loader.pendingValidSet = nil
			e.loader.pendingBigrams = nil
			e.loader.pendingLoaded = nil
		}
		return nil
	}

	// Case 2: Direct update / overlay addition without a new staged manifest.
	// If the active manifest explicitly declares this key, validate SHA-256 and count strictly.
	// If the key is NOT declared in the active manifest (overlay extension), allow adding it
	// without breaking existing tables or corrupting the active manifest.
	strictAgainstActive := curManifest != nil && curManifest.Files[key] != ""
	if strictAgainstActive {
		if curManifest.Files[key] != base {
			return fmt.Errorf("ruspell: active manifest expects %s for %q, got %s", curManifest.Files[key], key, base)
		}
		if err := verifyManifestSHA256(curManifest, base, data, true); err != nil {
			return err
		}
	}

	switch key {
	case "unigrams":
		maxEnt := limits.maxUnigramEntries
		if strictAgainstActive {
			if exp, has := curManifest.Counts["unigrams"]; has && exp >= 0 && exp < maxEnt {
				maxEnt = exp + 1
			}
		}
		u, rawCnt, err := parseUnigramsTSV(data, maxEnt, limits)
		if err != nil {
			return fmt.Errorf("ruspell: parse %s: %w", base, err)
		}
		if strictAgainstActive {
			if err := verifyManifestCount(curManifest, "unigrams", rawCnt, len(u)); err != nil {
				return err
			}
		}
		var existingValidSet *compactValidSet
		var existingBigrams *compactBigramTable
		if curModel != nil {
			existingValidSet = curModel.validSet
			existingBigrams = curModel.bigrams
		}
		nextModel, err := buildUnigramModelWithValidSetChecked(u, existingValidSet, limits)
		if err != nil {
			return err
		}
		if strictAgainstActive {
			if err := verifyManifestCount(curManifest, "unigrams", nextModel.unigramCnt, nextModel.unigramCnt); err != nil {
				return err
			}
		}
		nextModel.bigrams = existingBigrams
		e.snap.Store(&engineSnapshot{
			model:    nextModel,
			manifest: curManifest,
		})
		return nil

	case "valid_words":
		maxEnt := limits.maxValidWordEntries
		if strictAgainstActive {
			if exp, has := curManifest.Counts["valid_words"]; has && exp >= 0 && exp < maxEnt {
				maxEnt = exp + 1
			}
		}
		vs, vRawCnt, vUniqueCnt, err := parseValidSetFromBytes(data, base, maxEnt, limits)
		if err != nil {
			return fmt.Errorf("ruspell: parse %s: %w", base, err)
		}
		if strictAgainstActive {
			if err := verifyManifestCount(curManifest, "valid_words", vRawCnt, vUniqueCnt); err != nil {
				return err
			}
		}
		var nextModel *unigramModel
		if curModel != nil {
			nextModel = &unigramModel{
				words:      curModel.words,
				deletes:    curModel.deletes,
				validSet:   vs,
				bigrams:    curModel.bigrams,
				unigramCnt: curModel.unigramCnt,
				maxFreq:    curModel.maxFreq,
			}
		} else {
			nextModel = &unigramModel{validSet: vs}
		}
		e.snap.Store(&engineSnapshot{
			model:    nextModel,
			manifest: curManifest,
		})
		return nil

	case "bigrams":
		maxEnt := limits.maxBigramEntries
		if strictAgainstActive {
			if exp, has := curManifest.Counts["bigrams"]; has && exp >= 0 && exp < maxEnt {
				maxEnt = exp + 1
			}
		}
		bt, bRawCnt, bUniqueCnt, err := parseBigramTable(data, maxEnt, limits)
		if err != nil {
			return fmt.Errorf("ruspell: parse %s: %w", base, err)
		}
		if strictAgainstActive {
			if err := verifyManifestCount(curManifest, "bigrams", bRawCnt, bUniqueCnt); err != nil {
				return err
			}
		}
		var nextModel *unigramModel
		if curModel != nil {
			nextModel = &unigramModel{
				words:      curModel.words,
				deletes:    curModel.deletes,
				validSet:   curModel.validSet,
				bigrams:    bt,
				unigramCnt: curModel.unigramCnt,
				maxFreq:    curModel.maxFreq,
			}
		} else {
			nextModel = &unigramModel{bigrams: bt}
		}
		e.snap.Store(&engineSnapshot{
			model:    nextModel,
			manifest: curManifest,
		})
		return nil
	}
	return fmt.Errorf("ruspell: unsupported table key %q", key)
}

func cloneManifest(m *Manifest) *Manifest {
	if m == nil {
		return nil
	}
	cp := &Manifest{
		SchemaVersion:    m.SchemaVersion,
		ModelVersion:     m.ModelVersion,
		EngineMinVersion: m.EngineMinVersion,
	}
	if m.Files != nil {
		cp.Files = make(map[string]string, len(m.Files))
		for k, v := range m.Files {
			cp.Files[k] = v
		}
	}
	if m.Counts != nil {
		cp.Counts = make(map[string]int, len(m.Counts))
		for k, v := range m.Counts {
			cp.Counts[k] = v
		}
	}
	if m.SHA256 != nil {
		cp.SHA256 = make(map[string]string, len(m.SHA256))
		for k, v := range m.SHA256 {
			cp.SHA256[k] = v
		}
	}
	return cp
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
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
	if strings.TrimSpace(m.ModelVersion) == "" {
		return nil, errors.New("ruspell: manifest.json missing required model_version")
	}
	if strings.TrimSpace(m.EngineMinVersion) == "" {
		return nil, errors.New("ruspell: manifest.json missing required engine_min_version")
	}
	ok, err := engineSatisfiesMinVersion(Version, m.EngineMinVersion)
	if err != nil {
		return nil, fmt.Errorf("ruspell: invalid manifest engine_min_version %q: %w", m.EngineMinVersion, err)
	}
	if !ok {
		return nil, fmt.Errorf("ruspell: model requires engine >= %s, current engine is %s",
			m.EngineMinVersion, Version)
	}
	if len(m.Files) == 0 {
		return nil, errors.New("ruspell: manifest.json must declare at least one model file in files")
	}
	for key, fname := range m.Files {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(fname) == "" || !fs.ValidPath(fname) {
			return nil, fmt.Errorf("ruspell: manifest.json invalid file declaration %q -> %q", key, fname)
		}
		sum, hasSum := m.SHA256[fname]
		if !hasSum || !isValidSHA256Hex(sum) {
			return nil, fmt.Errorf("ruspell: manifest.json missing or invalid sha256 for %q (%s)", key, fname)
		}
		cnt, hasCnt := m.Counts[key]
		if !hasCnt || cnt < 0 {
			return nil, fmt.Errorf("ruspell: manifest.json missing or invalid count for %q", key)
		}
	}
	return &m, nil
}

func verifyManifestSHA256(m *Manifest, fname string, raw []byte, required bool) error {
	if m == nil {
		return nil
	}
	expected, ok := m.SHA256[fname]
	if !ok {
		if required {
			return fmt.Errorf("ruspell: manifest missing sha256 for %s", fname)
		}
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
	if m == nil {
		return nil
	}
	expected, ok := m.Counts[key]
	if !ok {
		return fmt.Errorf("ruspell: manifest missing count for %q", key)
	}
	if rawCount != expected || uniqueCount != expected {
		return fmt.Errorf("ruspell: manifest count mismatch for %q: expected %d, got %d raw / %d unique",
			key, expected, rawCount, uniqueCount)
	}
	return nil
}

func isValidSemVerIdent(id string, isPrerelease bool) bool {
	if id == "" {
		return false
	}
	allDigits := true
	for i := 0; i < len(id); i++ {
		c := id[i]
		isDig := c >= '0' && c <= '9'
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-'
		if !isDig && !isAlpha {
			return false
		}
		if !isDig {
			allDigits = false
		}
	}
	if isPrerelease && allDigits && len(id) > 1 && id[0] == '0' {
		return false
	}
	return true
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func compareNumericIdent(a, b string) int {
	// Overflow-safe comparison of arbitrary-length non-negative ASCII integers without leading zeros.
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func parseSemVerStrict(v string) (string, string, string, []string, error) {
	s := v
	if s == "" || strings.TrimSpace(s) != s {
		return "", "", "", nil, fmt.Errorf("invalid semver %q: unexpected whitespace", v)
	}
	if coreAndPre, build, hasPlus := strings.Cut(s, "+"); hasPlus {
		if build == "" {
			return "", "", "", nil, fmt.Errorf("invalid semver %q: empty build metadata", v)
		}
		for _, id := range strings.Split(build, ".") {
			if !isValidSemVerIdent(id, false) {
				return "", "", "", nil, fmt.Errorf("invalid semver %q: bad build metadata %q", v, id)
			}
		}
		s = coreAndPre
	}
	core, pre, hasPre := strings.Cut(s, "-")
	var preParts []string
	if hasPre {
		if pre == "" {
			return "", "", "", nil, fmt.Errorf("invalid semver %q: empty prerelease", v)
		}
		preParts = strings.Split(pre, ".")
		for _, id := range preParts {
			if !isValidSemVerIdent(id, true) {
				return "", "", "", nil, fmt.Errorf("invalid semver %q: bad prerelease %q", v, id)
			}
		}
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return "", "", "", nil, fmt.Errorf("invalid semver %q", v)
	}
	validateCoreNum := func(p string) (string, error) {
		if p == "" || !isAllDigits(p) {
			return "", fmt.Errorf("invalid semver %q", v)
		}
		if len(p) > 1 && p[0] == '0' {
			return "", fmt.Errorf("invalid semver %q: leading zero", v)
		}
		return p, nil
	}
	maj, err := validateCoreNum(parts[0])
	if err != nil {
		return "", "", "", nil, err
	}
	min, err := validateCoreNum(parts[1])
	if err != nil {
		return "", "", "", nil, err
	}
	pat, err := validateCoreNum(parts[2])
	if err != nil {
		return "", "", "", nil, err
	}
	return maj, min, pat, preParts, nil
}

func compareSemVerPrerelease(a, b []string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] == b[i] {
			continue
		}
		aNum := isAllDigits(a[i])
		bNum := isAllDigits(b[i])
		if aNum && bNum {
			return compareNumericIdent(a[i], b[i])
		}
		if aNum != bNum {
			// SemVer 2.0: numeric identifiers always have lower precedence than non-numeric
			if aNum {
				return -1
			}
			return 1
		}
		if a[i] < b[i] {
			return -1
		}
		return 1
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

func engineSatisfiesMinVersion(engineVer, minVer string) (bool, error) {
	emaj, emin, epat, epre, err := parseSemVerStrict(engineVer)
	if err != nil {
		return false, err
	}
	mmaj, mmin, mpat, mpre, err := parseSemVerStrict(minVer)
	if err != nil {
		return false, err
	}
	if c := compareNumericIdent(emaj, mmaj); c != 0 {
		return c > 0, nil
	}
	if c := compareNumericIdent(emin, mmin); c != 0 {
		return c > 0, nil
	}
	if c := compareNumericIdent(epat, mpat); c != 0 {
		return c > 0, nil
	}
	// Release > prerelease on equal core version (SemVer 2.0)
	if len(epre) == 0 && len(mpre) == 0 {
		return true, nil
	}
	if len(epre) == 0 {
		return true, nil
	}
	if len(mpre) == 0 {
		return false, nil
	}
	return compareSemVerPrerelease(epre, mpre) >= 0, nil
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

func readOSFileLimited(filePath string, maxBytes int) ([]byte, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil {
		if info.IsDir() {
			return nil, fmt.Errorf("ruspell: %q is a directory", filePath)
		}
		if info.Size() > int64(maxBytes) {
			return nil, fmt.Errorf("%w: %s compressed size %d exceeds limit %d", ErrModelLimitExceeded, filePath, info.Size(), maxBytes)
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxBytes {
		return nil, fmt.Errorf("%w: %s size exceeds limit %d", ErrModelLimitExceeded, filePath, maxBytes)
	}
	return raw, nil
}

// WithWhitelistFile loads a plain or gzip-compressed newline/TSV word list from path
// and returns a lightweight zero-copy clone of Engine sharing the base model arenas.
func (e *Engine) WithWhitelistFile(filePath string) (*Engine, error) {
	if e == nil {
		return nil, errors.New("ruspell: cannot layer whitelist onto nil Engine")
	}
	limits := activeLoadLimits
	raw, err := readOSFileLimited(filePath, limits.maxCompressedBytes)
	if err != nil {
		return nil, fmt.Errorf("ruspell: read whitelist %q: %w", filePath, err)
	}
	words, err := parseWordList(raw, limits.maxListEntries, limits)
	if err != nil {
		return nil, fmt.Errorf("ruspell: parse whitelist %q: %w", filePath, err)
	}
	return e.WithWhitelist(words...), nil
}

// WithOverridesFile loads a plain or gzip-compressed TSV overrides file (src<TAB>dst)
// and returns a lightweight zero-copy clone of Engine sharing the base model arenas.
func (e *Engine) WithOverridesFile(filePath string) (*Engine, error) {
	if e == nil {
		return nil, errors.New("ruspell: cannot layer overrides onto nil Engine")
	}
	limits := activeLoadLimits
	raw, err := readOSFileLimited(filePath, limits.maxCompressedBytes)
	if err != nil {
		return nil, fmt.Errorf("ruspell: read overrides %q: %w", filePath, err)
	}
	pairs, err := parseOverridesTSV(raw, limits.maxListEntries, limits)
	if err != nil {
		return nil, fmt.Errorf("ruspell: parse overrides %q: %w", filePath, err)
	}
	return e.WithOverrides(pairs), nil
}

// WithWhitelistBytes parses one or more in-memory plain UTF-8 or gzip-compressed
// newline/TSV word lists (ideal for go:embed or preloaded byte buffers) and returns
// a lightweight zero-copy clone of Engine sharing the base model arenas.
//
// Empty blobs are skipped. All blobs in a single call share cumulative compressed-size,
// decompressed-size, and entry-count budgets (ErrModelLimitExceeded) as well as strict
// UTF-8 validation. The resulting Engine produces the exact same Fingerprint() as loading
// the identical words via WithWhitelist or WithWhitelistFile.
func (e *Engine) WithWhitelistBytes(blobs ...[]byte) (*Engine, error) {
	if e == nil {
		return nil, errors.New("ruspell: cannot layer whitelist onto nil Engine")
	}
	limits := activeLoadLimits
	wl := make(map[string]struct{}, len(e.whitelist)+64)
	for k := range e.whitelist {
		wl[k] = struct{}{}
	}
	remComp := limits.maxCompressedBytes
	remDecomp := limits.maxDecompressedBytes
	remEntries := limits.maxListEntries
	for i, blob := range blobs {
		if len(blob) == 0 {
			continue
		}
		if len(blob) > remComp {
			return nil, fmt.Errorf("ruspell: parse whitelist blob #%d: %w: combined compressed payload exceeds limit %d",
				i, ErrModelLimitExceeded, limits.maxCompressedBytes)
		}
		remComp -= len(blob)
		blobLimits := limits
		blobLimits.maxCompressedBytes = len(blob)
		blobLimits.maxDecompressedBytes = remDecomp
		words, decompRead, err := parseWordListCounted(blob, remEntries, blobLimits)
		if err != nil {
			return nil, fmt.Errorf("ruspell: parse whitelist blob #%d: %w", i, err)
		}
		remDecomp -= decompRead
		remEntries -= len(words)
		for _, w := range words {
			if norm := normalizeKey(strings.TrimSpace(w)); norm != "" {
				wl[norm] = struct{}{}
			}
		}
	}
	cp := e.shallowClone()
	cp.whitelist = wl
	return cp, nil
}

// WithOverridesBytes parses one or more in-memory plain UTF-8 or gzip-compressed TSV
// override blobs ("src<TAB>dst", ideal for go:embed or preloaded buffers) and returns
// a lightweight zero-copy clone of Engine sharing the base model arenas.
//
// Blobs are layered in order (later rows/blobs deterministically win for duplicate normalized keys).
// Empty blobs are skipped. All blobs in a single call share cumulative compressed-size,
// decompressed-size, and accepted-entry-count budgets (ErrModelLimitExceeded, invariant to how
// rows are split across blobs) as well as strict UTF-8 validation. The resulting Engine produces
// the exact same Fingerprint() as WithOverridesFile or WithOverrides (when input map keys do not
// collide after lowercase / ё→е normalization).
func (e *Engine) WithOverridesBytes(blobs ...[]byte) (*Engine, error) {
	if e == nil {
		return nil, errors.New("ruspell: cannot layer overrides onto nil Engine")
	}
	limits := activeLoadLimits
	ov := make(map[string]string, len(e.overrides)+64)
	for k, v := range e.overrides {
		ov[k] = v
	}
	remComp := limits.maxCompressedBytes
	remDecomp := limits.maxDecompressedBytes
	remEntries := limits.maxListEntries
	for i, blob := range blobs {
		if len(blob) == 0 {
			continue
		}
		if len(blob) > remComp {
			return nil, fmt.Errorf("ruspell: parse overrides blob #%d: %w: combined compressed payload exceeds limit %d",
				i, ErrModelLimitExceeded, limits.maxCompressedBytes)
		}
		remComp -= len(blob)
		blobLimits := limits
		blobLimits.maxCompressedBytes = len(blob)
		blobLimits.maxDecompressedBytes = remDecomp
		pairs, accepted, decompRead, err := parseOverridesTSVCounted(blob, remEntries, blobLimits)
		if err != nil {
			return nil, fmt.Errorf("ruspell: parse overrides blob #%d: %w", i, err)
		}
		remDecomp -= decompRead
		remEntries -= accepted
		for k, v := range pairs {
			nk := normalizeKey(strings.TrimSpace(k))
			nv := strings.TrimSpace(v)
			if nk != "" && nv != "" {
				ov[nk] = nv
			}
		}
	}
	cp := e.shallowClone()
	cp.overrides = ov
	return cp, nil
}

// WithOptions returns a lightweight zero-copy clone of Engine with new default Options.
func (e *Engine) WithOptions(opts Options) *Engine {
	cp := e.shallowClone()
	cp.opts = opts
	return cp
}

func (e *Engine) shallowClone() *Engine {
	return &Engine{
		snap:      e.snap,
		whitelist: e.whitelist,
		overrides: e.overrides,
		opts:      e.opts,
		loader:    e.loader,
	}
}

func (e *Engine) loadSnapshot() *engineSnapshot {
	if e == nil || e.snap == nil {
		return nil
	}
	return e.snap.Load()
}

// Manifest returns a deep copy of the loaded model manifest, or nil if none was loaded.
// Mutating the returned Manifest never affects the Engine or its clones.
func (e *Engine) Manifest() *Manifest {
	snap := e.loadSnapshot()
	if snap == nil || snap.manifest == nil {
		return nil
	}
	return cloneManifest(snap.manifest)
}

// Stats returns counts for the loaded model arenas and overlays from one consistent snapshot.
func (e *Engine) Stats() Stats {
	if e == nil {
		return Stats{}
	}
	st := Stats{
		Whitelist: len(e.whitelist),
		Overrides: len(e.overrides),
	}
	if snap := e.loadSnapshot(); snap != nil {
		if m := snap.model; m != nil {
			st.ValidWords = m.totalValidCount()
			st.Unigrams = m.unigramCnt
			st.Bigrams = m.bigrams.Len()
			if m.deletes != nil {
				st.DeleteKeys = m.deletes.keys
			}
		}
		if snap.manifest != nil {
			st.ModelVersion = snap.manifest.ModelVersion
		}
	}
	return st
}

// InVocab reports whether a single word is recognized in the active Engine snapshot
// (unigrams hash table, valid_words compact 48-bit fingerprint filter, standard
// single-letter Russian function words when a model is loaded, or the engine's active
// whitelist) after standard normalization (trim outer whitespace, lowercase, ё→е, U+2011→-).
// Empty inputs, strings containing internal whitespace, and strings containing NUL bytes
// return false even if passed to WithWhitelist.
// Note: membership in valid_words uses bucket binary search over 48-bit fingerprints
// (probabilistic filter with negligible collision probability).
func (e *Engine) InVocab(word string) bool {
	if e == nil {
		return false
	}
	var model *unigramModel
	if snap := e.loadSnapshot(); snap != nil {
		model = snap.model
	}
	return e.inVocabWithModel(model, word)
}

func (e *Engine) inVocabWithModel(model *unigramModel, word string) bool {
	if e == nil {
		return false
	}
	norm := normalizeKey(strings.TrimSpace(word))
	if norm == "" {
		return false
	}
	for _, r := range norm {
		if r == 0 || unicode.IsSpace(r) {
			return false
		}
	}
	if _, ok := e.whitelist[norm]; ok {
		return true
	}
	if model == nil {
		return false
	}
	return model.isValidOrSingleRU(norm)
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
	opts.DisableBigrams = true
	opts.DisableSegmentation = true
	opts.DisableOverrides = true
	return e.CheckWithOptions(text, opts).Corrected
}

// Check analyzes text and returns structured corrections plus the repaired string.
func (e *Engine) Check(text string) Result {
	return e.CheckWithOptions(text, e.opts)
}

// hasClauseBoundary returns true when the text crosses a newline or sentence/clause separator
// (including Unicode ellipsis and dashes) so layout context never leaks across boundaries.
func hasClauseBoundary(gap string) bool {
	if gap == "" {
		return false
	}
	hasNonASCII := false
	for i := 0; i < len(gap); i++ {
		b := gap[i]
		if b >= utf8.RuneSelf {
			hasNonASCII = true
			continue
		}
		switch b {
		case '\n', '\r', '.', '!', '?', ';', ':', '(', ')', '[', ']':
			return true
		}
	}
	if !hasNonASCII {
		return false
	}
	return strings.Contains(gap, "…") || strings.Contains(gap, "—") || strings.Contains(gap, "–")
}

func isLayoutOuterPunctRune(r rune) bool {
	switch r {
	case '.', ',', ';', ':', '!', '?', '(', ')', '[', ']', '"',
		'…', '—', '–', '»', '”':
		return true
	}
	return false
}

// tokenExternalSuffix returns the trailing punctuation of tok that stays OUTSIDE any
// accepted layout conversion. Special tokens (URL, email, HTML/tags) stay opaque ("").
// An unpromoted ambiguous decision or cancelled decision leaves trailing punctuation external.
func tokenExternalSuffix(t token, d layoutDecision) string {
	if t.Kind != tokWord {
		return ""
	}
	s := t.Text
	if d.convert && d.trimmedEnd > 0 && d.trimmedEnd <= len(s) {
		return s[d.trimmedEnd:]
	}
	end := len(s)
	for end > 0 {
		b := s[end-1]
		if b < utf8.RuneSelf {
			if !isLayoutOuterPunctRune(rune(b)) {
				break
			}
			end--
			continue
		}
		r, sz := utf8.DecodeLastRuneInString(s[:end])
		if !isLayoutOuterPunctRune(r) {
			break
		}
		end -= sz
	}
	return s[end:]
}

func unconvertedLatinCore(t token, d layoutDecision) (string, bool) {
	if t.Kind != tokWord || d.convert || d.ambiguous || !isAllASCII(t.Text) || hasDigit(t.Text) {
		return "", false
	}
	suffix := tokenExternalSuffix(t, d)
	core := t.Text[:len(t.Text)-len(suffix)]
	if core == "" || !isPureLatinWord(core) {
		return "", false
	}
	return core, true
}

func exposesBoundaryOnCancel(t token, d layoutDecision) bool {
	return d.convert &&
		d.trailingPunctOnly &&
		!hasClauseBoundary(tokenExternalSuffix(t, d)) &&
		hasClauseBoundary(tokenExternalSuffix(t, layoutDecision{}))
}

func layoutBoundaryAfter(text string, left, right token, d layoutDecision) bool {
	if hasClauseBoundary(text[left.ByteEnd:right.ByteStart]) {
		return true
	}
	return left.Kind == tokWord && hasClauseBoundary(tokenExternalSuffix(left, d))
}

type layoutGapKind struct {
	hardBoundary bool
	plain        bool
	horizontal   bool
	singleComma  bool
}

func classifyLayoutGap(text string, tokens []token, decs []layoutDecision, leftIdx, rightIdx int) layoutGapKind {
	left := tokens[leftIdx]
	right := tokens[rightIdx]
	gap := text[left.ByteEnd:right.ByteStart]
	tail := tokenExternalSuffix(left, decs[leftIdx])
	if hasClauseBoundary(gap) || hasClauseBoundary(tail) {
		return layoutGapKind{hardBoundary: true}
	}
	plain := false
	horiz := false
	if tail == "" && len(gap) > 0 {
		allASCIIPlain := true
		for i := 0; i < len(gap); i++ {
			if gap[i] != ' ' && gap[i] != '\t' {
				allASCIIPlain = false
				break
			}
		}
		plain = allASCIIPlain
		if plain {
			horiz = true
		} else {
			horiz = isHorizontalSpaceOnly(gap)
		}
	}
	singleComma := false
	if len(gap) > 0 || len(tail) > 0 {
		commas := 0
		ok := true
		for i := 0; i < len(tail); i++ {
			if tail[i] == ',' {
				commas++
			} else {
				ok = false
				break
			}
		}
		if ok {
			for i := 0; i < len(gap); i++ {
				switch gap[i] {
				case ' ', '\t':
				case ',':
					commas++
				default:
					ok = false
				}
				if !ok {
					break
				}
			}
		}
		singleComma = ok && commas <= 1
	}
	return layoutGapKind{
		plain:       plain,
		horizontal:  horiz,
		singleComma: singleComma,
	}
}

type layoutTokenFacts struct {
	latinAnchor  bool
	latinBridge  bool
	latinCoreLen int
	ascii        bool
	numericSKU   bool
}

// resolveLayoutDecisions runs the canonical 4-stage keyboard layout pipeline:
//   1. Independent single-token scoring (D0) + immutable initial Latin facts.
//   2. Left-to-right resolution of boundary-exposing trailingPunctOnly + final clause segmentation.
//   3. Clause-local Zero-Harm cancellations (remaining trailingPunctOnly, then 2-level batched
//      shortVowellessCollision and enPlausibleCollision guards -> D1).
//   4. Post-cancellation bridge refresh + batched Pass-2 ambiguous promotion (-> D2).
func (e *Engine) resolveLayoutDecisions(text string, tokens []token, opts Options, textHasLower bool, model *unigramModel) []layoutDecision {
	n := len(tokens)
	layoutDecs := make([]layoutDecision, n)
	if opts.DisableLayout || n == 0 {
		return layoutDecs
	}

	// Stage 1: Independent single-token scoring (each token scored exactly once).
	facts := make([]layoutTokenFacts, n)
	anyLayoutCand := false
	for i := 0; i < n; i++ {
		tok := tokens[i]
		if tok.Kind != tokWord {
			continue
		}
		ascii := isAllASCII(tok.Text)
		digits := hasDigit(tok.Text)
		facts[i].ascii = ascii
		if digits {
			facts[i].numericSKU = !hasCyrillic(tok.Text)
			continue
		}
		var dec layoutDecision
		if !opts.IgnoreLatin && ascii {
			dec = e.evaluateLayoutToken(tok, opts, textHasLower, model)
		} else if !opts.DisableRUToENLayout && isPureCyrillicWord(tok.Text) {
			if d := e.evaluateRUToENLayoutToken(tok, opts, model); d.convert {
				dec = d
			}
		} else if !opts.IgnoreLatin && hasCyrillic(tok.Text) && hasASCIIAlpha(tok.Text) {
			if d := e.evaluateMixedScriptLayoutToken(tok, opts, model); d.convert {
				dec = d
			}
		}
		// Reject any decision with invalid trimmedEnd so boundary and Correction builders never diverge.
		if dec.convert && (dec.trimmedEnd <= 0 || dec.trimmedEnd > len(tok.Text)) {
			dec = layoutDecision{}
		}
		layoutDecs[i] = dec
		if dec.convert || dec.ambiguous {
			anyLayoutCand = true
		}
		if !opts.IgnoreLatin && ascii {
			if core, ok := unconvertedLatinCore(tok, dec); ok {
				facts[i].latinBridge = true
				facts[i].latinCoreLen = len(core)
				if len(core) >= 3 {
					low := strings.ToLower(core)
					if _, isProt := protectedLatinWords[low]; isProt || looksLikeEnglishOrBrand(low) {
						facts[i].latinAnchor = true
					}
				}
			}
		}
	}

	if !anyLayoutCand {
		return layoutDecs
	}

	// Stage 2–4: Finalize clause boundaries left-to-right, then run clause-local cancellations and Pass 2.
	clauseStart := 0
	for clauseStart < n {
		// Stage 2: Resolve boundary-exposing trailingPunctOnly using already-fixed left prefix,
		// then finalize clauseEnd via unified layoutBoundaryAfter.
		anchorsInPrefix := 0
		clauseEnd := clauseStart
		for clauseEnd < n {
			i := clauseEnd
			if !opts.ByWords && !opts.IgnoreLatin &&
				exposesBoundaryOnCancel(tokens[i], layoutDecs[i]) &&
				anchorsInPrefix > 0 &&
				i > clauseStart &&
				facts[i-1].latinBridge &&
				facts[i-1].latinCoreLen >= 2 &&
				classifyLayoutGap(text, tokens, layoutDecs, i-1, i).plain {
				layoutDecs[i] = layoutDecision{}
			}
			if facts[i].latinAnchor {
				anchorsInPrefix++
			}
			clauseEnd++
			if clauseEnd < n && layoutBoundaryAfter(text, tokens[i], tokens[clauseEnd], layoutDecs[i]) {
				break
			}
		}

		clauseLen := clauseEnd - clauseStart
		strongRealLatin := anchorsInPrefix

		// Stage 3a: Remaining non-boundary trailingPunctOnly cancellations (e.g. "Casio fr,").
		// Tokens that would expose a hard boundary on cancel are intentionally NOT cancelled
		// by a right-side anchor, keeping clause boundaries strictly consistent.
		if !opts.ByWords && !opts.IgnoreLatin && strongRealLatin > 0 {
			for i := clauseStart; i < clauseEnd; i++ {
				dec := layoutDecs[i]
				if dec.convert && dec.trailingPunctOnly && !exposesBoundaryOnCancel(tokens[i], dec) &&
					i > clauseStart && facts[i-1].latinBridge && facts[i-1].latinCoreLen >= 2 &&
					classifyLayoutGap(text, tokens, layoutDecs, i-1, i).plain {
					layoutDecs[i] = layoutDecision{}
				}
			}
		}

		// Stage 3b: Clause-local Zero-Harm cancellations for shortVowellessCollision & enPlausibleCollision.
		// Solid independent EN->RU counts are computed AFTER all trailingPunctOnly cancellations.
		hasShortVowelless := false
		hasEnPlausible := false
		if !opts.ByWords && !opts.IgnoreLatin {
			for i := clauseStart; i < clauseEnd; i++ {
				d := layoutDecs[i]
				if !d.convert {
					continue
				}
				if d.shortVowellessCollision {
					hasShortVowelless = true
				}
				if d.enPlausibleCollision {
					hasEnPlausible = true
				}
			}
		}
		if !opts.ByWords && !opts.IgnoreLatin && (hasShortVowelless || (strongRealLatin > 0 && hasEnPlausible)) {
			strongLongENToRU := make([]bool, clauseLen)
			otherSolidStrongENToRU := 0
			for i := clauseStart; i < clauseEnd; i++ {
				d := layoutDecs[i]
				if d.convert && d.strong && facts[i].ascii &&
					!d.enPlausibleCollision && !d.shortVowellessCollision {
					otherSolidStrongENToRU++
					if d.trimmedEnd >= 4 {
						strongLongENToRU[i-clauseStart] = true
					}
				}
			}

			// Level 1: Direct adjacency (distance == 1) to an independent Latin anchor,
			// or numeric SKU neighbor when otherSolidStrongENToRU == 0.
			cancelDirect := make([]bool, clauseLen)
			adjStrongLongCache := make([]bool, clauseLen)
			for i := clauseStart; i < clauseEnd; i++ {
				k := i - clauseStart
				dec := layoutDecs[i]
				if !dec.convert {
					continue
				}
				if dec.shortVowellessCollision {
					adjStrongLong := (i > clauseStart && strongLongENToRU[k-1] && classifyLayoutGap(text, tokens, layoutDecs, i-1, i).plain) ||
						(i+1 < clauseEnd && strongLongENToRU[k+1] && classifyLayoutGap(text, tokens, layoutDecs, i, i+1).plain)
					adjStrongLongCache[k] = adjStrongLong
					if adjStrongLong {
						continue
					}
					if strongRealLatin > 0 {
						if (i > clauseStart && facts[i-1].latinAnchor && classifyLayoutGap(text, tokens, layoutDecs, i-1, i).singleComma) ||
							(i+1 < clauseEnd && facts[i+1].latinAnchor && classifyLayoutGap(text, tokens, layoutDecs, i, i+1).singleComma) {
							cancelDirect[k] = true
							continue
						}
					}
					if otherSolidStrongENToRU == 0 {
						if (i > clauseStart && facts[i-1].numericSKU && classifyLayoutGap(text, tokens, layoutDecs, i-1, i).horizontal) ||
							(i+1 < clauseEnd && facts[i+1].numericSKU && classifyLayoutGap(text, tokens, layoutDecs, i, i+1).horizontal) {
							cancelDirect[k] = true
						}
					}
					continue
				}
				if strongRealLatin > 0 && dec.enPlausibleCollision {
					if (i > clauseStart && facts[i-1].latinAnchor && classifyLayoutGap(text, tokens, layoutDecs, i-1, i).plain) ||
						(i+1 < clauseEnd && facts[i+1].latinAnchor && classifyLayoutGap(text, tokens, layoutDecs, i, i+1).plain) {
						cancelDirect[k] = true
					}
				}
			}

			// Frozen bridge mask for Level 2: initial Latin bridges + unconverted Stage-3a
			// Latin tokens + Level-1 cancelled tokens whose post-cancel core is pure Latin.
			bridgeForGuard := make([]bool, clauseLen)
			for i := clauseStart; i < clauseEnd; i++ {
				k := i - clauseStart
				if facts[i].latinBridge {
					bridgeForGuard[k] = true
					continue
				}
				if _, ok := unconvertedLatinCore(tokens[i], layoutDecs[i]); ok {
					bridgeForGuard[k] = true
					continue
				}
				if cancelDirect[k] {
					if _, ok := unconvertedLatinCore(tokens[i], layoutDecision{}); ok {
						bridgeForGuard[k] = true
					}
				}
			}

			// Level 2: Distance == 2 to an independent Latin anchor across one frozen bridge token.
			cancelIndirect := make([]bool, clauseLen)
			if strongRealLatin > 0 {
				for i := clauseStart; i < clauseEnd; i++ {
					k := i - clauseStart
					dec := layoutDecs[i]
					if !dec.convert || cancelDirect[k] {
						continue
					}
					if dec.shortVowellessCollision {
						if adjStrongLongCache[k] {
							continue
						}
						if i-2 >= clauseStart && bridgeForGuard[k-1] && facts[i-2].latinAnchor &&
							classifyLayoutGap(text, tokens, layoutDecs, i-1, i).singleComma &&
							classifyLayoutGap(text, tokens, layoutDecs, i-2, i-1).singleComma {
							cancelIndirect[k] = true
						} else if i+2 < clauseEnd && bridgeForGuard[k+1] && facts[i+2].latinAnchor &&
							classifyLayoutGap(text, tokens, layoutDecs, i, i+1).singleComma &&
							classifyLayoutGap(text, tokens, layoutDecs, i+1, i+2).singleComma {
							cancelIndirect[k] = true
						}
						continue
					}
					if dec.enPlausibleCollision {
						if i-2 >= clauseStart && bridgeForGuard[k-1] && facts[i-2].latinAnchor &&
							classifyLayoutGap(text, tokens, layoutDecs, i-1, i).plain &&
							classifyLayoutGap(text, tokens, layoutDecs, i-2, i-1).plain {
							cancelIndirect[k] = true
						} else if i+2 < clauseEnd && bridgeForGuard[k+1] && facts[i+2].latinAnchor &&
							classifyLayoutGap(text, tokens, layoutDecs, i, i+1).plain &&
							classifyLayoutGap(text, tokens, layoutDecs, i+1, i+2).plain {
							cancelIndirect[k] = true
						}
					}
				}
			}

			// Apply all cancellations in one batch.
			for k := 0; k < clauseLen; k++ {
				if cancelDirect[k] || cancelIndirect[k] {
					layoutDecs[clauseStart+k] = layoutDecision{}
				}
			}
		}

		// Stage 4: Recompute post-cancellation Latin bridges & strongENToRU (keeping initial
		// immutable latinAnchors and strongRealLatin), then run batched Pass-2 promotion.
		strongENToRU := 0
		pass2LatinBridges := make([]bool, clauseLen)
		for i := clauseStart; i < clauseEnd; i++ {
			d := layoutDecs[i]
			if _, ok := unconvertedLatinCore(tokens[i], d); ok {
				pass2LatinBridges[i-clauseStart] = true
			}
			if d.convert && d.strong && facts[i].ascii {
				strongENToRU++
			}
		}

		if !opts.ByWords && !opts.IgnoreLatin && strongENToRU > 0 &&
			(strongRealLatin == 0 || (strongENToRU >= 2 && strongENToRU > strongRealLatin)) {
			pass2AnchorBridge := func(idx int) bool {
				t := tokens[idx]
				if t.Kind != tokWord || hasCyrillic(t.Text) {
					return false
				}
				if pass2LatinBridges[idx-clauseStart] || facts[idx].numericSKU {
					return true
				}
				d := layoutDecs[idx]
				return facts[idx].ascii && d.ambiguous && !d.convert && !d.strong
			}
			pass2StrongBridge := func(idx int) bool {
				t := tokens[idx]
				if t.Kind != tokWord || !facts[idx].ascii {
					return false
				}
				d := layoutDecs[idx]
				return d.convert || d.ambiguous
			}
			nearLatinAnchor := func(idx int) bool {
				if strongRealLatin == 0 {
					return false
				}
				for step := 1; step <= 2 && idx-step >= clauseStart; step++ {
					j := idx - step
					if facts[j].latinAnchor {
						return true
					}
					if !pass2AnchorBridge(j) {
						break
					}
				}
				for step := 1; step <= 2 && idx+step < clauseEnd; step++ {
					j := idx + step
					if facts[j].latinAnchor {
						return true
					}
					if !pass2AnchorBridge(j) {
						break
					}
				}
				return false
			}
			nearStrongENToRU := func(idx int) bool {
				for step := 1; step <= 2 && idx-step >= clauseStart; step++ {
					j := idx - step
					if layoutDecs[j].convert && layoutDecs[j].strong && facts[j].ascii {
						return true
					}
					if !pass2StrongBridge(j) {
						break
					}
				}
				for step := 1; step <= 2 && idx+step < clauseEnd; step++ {
					j := idx + step
					if layoutDecs[j].convert && layoutDecs[j].strong && facts[j].ascii {
						return true
					}
					if !pass2StrongBridge(j) {
						break
					}
				}
				return false
			}
			promote := make([]bool, clauseLen)
			for i := clauseStart; i < clauseEnd; i++ {
				d := layoutDecs[i]
				if !d.ambiguous || d.convert {
					continue
				}
				// If immediately preceded by a Cyrillic word (e.g. "ось z"), never convert.
				if i > clauseStart && hasCyrillic(tokens[i-1].Text) {
					continue
				}
				if nearLatinAnchor(i) {
					continue
				}
				if nearStrongENToRU(i) {
					promote[i-clauseStart] = true
				}
			}
			for k := 0; k < clauseLen; k++ {
				if promote[k] {
					idx := clauseStart + k
					layoutDecs[idx].convert = true
					layoutDecs[idx].confidence = 0.85
				}
			}
		}

		clauseStart = clauseEnd
	}

	return layoutDecs
}

// hasSentenceEnd returns true when the gap between two adjacent tokens ends a sentence
// (period, exclamation, question mark, ellipsis, or newline) or opens quoted direct speech
// after a colon (e.g. `он сказал: «Првиет, мир!»`). Plain dashes and mid-sentence opening
// quotes ("трасса Сосново – Луговое", "проект «Сириус»") are NOT sentence ends.
func hasSentenceEnd(gap string) bool {
	colonIdx := -1
	for i := 0; i < len(gap); i++ {
		switch gap[i] {
		case '\n', '\r', '.', '!', '?':
			return true
		case ':':
			if colonIdx < 0 {
				colonIdx = i
			}
		}
	}
	if strings.Contains(gap, "…") {
		return true
	}
	if colonIdx >= 0 && strings.ContainsAny(gap[colonIdx+1:], "«\"„“") {
		return true
	}
	return false
}

// isQuotedSingleTitle returns true when a TitleCase word is immediately wrapped on both sides
// by matching/standard quote marks (e.g. «Сильварис», «Алтима», "Нарвита"), which in Russian
// almost always denotes a proper name, brand, cultivar, or title rather than sentence prose.
func isQuotedSingleTitle(text string, tok token) bool {
	if !isTitleCaseWord(tok.Text) || tok.ByteStart <= 0 || tok.ByteEnd >= len(text) {
		return false
	}
	prevR, _ := utf8.DecodeLastRuneInString(text[:tok.ByteStart])
	nextR, _ := utf8.DecodeRuneInString(text[tok.ByteEnd:])
	openQ := prevR == '«' || prevR == '"' || prevR == '„' || prevR == '“'
	closeQ := nextR == '»' || nextR == '"' || nextR == '“' || nextR == '”'
	return openQ && closeQ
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

	// Take one consistent immutable model snapshot for the entire CheckWithOptions call.
	var model *unigramModel
	if snap := e.loadSnapshot(); snap != nil {
		model = snap.model
	}

	// Canonical 4-stage keyboard layout pipeline (D0 -> finalized boundaries -> D1 -> D2).
	layoutDecs := e.resolveLayoutDecisions(text, tokens, opts, textHasLower, model)

	var corrections []Correction
	var prevRepeatText string
	var prevRepeatEnd int
	var prevRepeatValid bool
	var prevCtxWord string

	recordUnchangedRepeat := func(tok token) {
		if tok.Kind != tokWord {
			prevRepeatValid = false
			return
		}
		_, end, core, _, ok := repeatWordCore(tok)
		if !ok {
			prevRepeatValid = false
			return
		}
		prevRepeatText = core
		prevRepeatEnd = end
		prevRepeatValid = true
	}

	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		norm := normalizeKey(tok.Text)
		atSentenceStart := i == 0
		hasPlainLeftGap := false
		if i > 0 {
			gap := text[tokens[i-1].ByteEnd:tok.ByteStart]
			hasPlainLeftGap = isPlainSpaceBetween(text, tokens[i-1], tok)
			prevTok := tokens[i-1]
			prevEndedSent := false
			if prevTok.Kind == tokWord {
				prevEndedSent = hasSentenceEnd(tokenExternalSuffix(prevTok, layoutDecs[i-1]))
			} else if len(prevTok.Text) > 0 {
				switch prevTok.Text[len(prevTok.Text)-1] {
				case '.', '!', '?':
					prevEndedSent = true
				}
			}
			if prevEndedSent || hasSentenceEnd(gap) {
				atSentenceStart = true
			}
		}
		prevCtx := ""
		nextCtx := ""
		if !opts.ByWords {
			if hasPlainLeftGap {
				prevCtx = prevCtxWord
			}
			if i+1 < len(tokens) && isPlainSpaceBetween(text, tok, tokens[i+1]) {
				nextCtx = normalizeContextToken(tokens[i+1].Text)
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
					prevRepeatValid = false
					prevCtxWord = normalizeContextToken(styled)
					continue
				}
			}
		}

		// 2. Consecutive repeat-word detection ("я полетел на на Кипр").
		// Compares adjacent unchanged word cores separated strictly by horizontal whitespace
		// (ignoring tokenizer-retained outer ASCII punct like "Parfum," so "Parfum, Parfum,"
		// is never flagged across a comma, while "Parfum Parfum," reports clean Word="Parfum").
		// Suppresses ALL_CAPS acronym vs normal case transitions ("ПО по USB", "по ПО"),
		// distinguishes "все" vs "всё", skips pure numbers ("100 100"), and yields to pending
		// layout fixes ("ghbdtn ghbdtn" -> "привет привет").
		if opts.FindRepeatWords && tok.Kind == tokWord && !layoutDecs[i].convert && prevRepeatValid {
			if coreStart, coreEnd, core, leftRunes, ok := repeatWordCore(tok); ok &&
				coreStart > prevRepeatEnd && coreStart <= len(text) &&
				isHorizontalSpaceOnly(text[prevRepeatEnd:coreStart]) &&
				equalRepeatWords(prevRepeatText, core) &&
				isAllUpperLetters(prevRepeatText) == isAllUpperLetters(core) {
				corrections = append(corrections, Correction{
					Code:       ErrorRepeatWord,
					Kind:       KindRepeat,
					Pos:        tok.RunePos + leftRunes,
					Row:        tok.Row,
					Col:        tok.Col + leftRunes,
					Len:        utf8.RuneCountInString(core),
					ByteStart:  coreStart,
					ByteEnd:    coreEnd,
					Word:       core,
					Corrected:  core,
					Confidence: 1.0,
					Candidates: nil,
				})
				prevRepeatText = core
				prevRepeatEnd = coreEnd
				prevRepeatValid = true
				prevCtxWord = normalizeContextToken(core)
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
			hasTrailingPunct := actualLen < len(tok.Text)
			fixed := dec.converted

			// If EN->RU converted Cyrillic word ALSO has a typo or missing space/hyphen and model is loaded, refine it!
			// When tokenizer-retained trailing punctuation stays outside actualLen (e.g. "Yjdsqujl.", "regbnmntktajy."),
			// never pull nextCtx across the punctuation boundary or leak prevCtxWord into the next clause/sentence.
			layoutNextCtx := nextCtx
			if hasTrailingPunct {
				layoutNextCtx = ""
			}
			nextPrevCtx := ""
			if !opts.DisableTypos && model != nil && isPureCyrillicWord(fixed) && !model.isValid(normalizeKey(fixed)) {
				cands, conf, tied := model.suggestTypoWithContext(fixed, prevCtx, layoutNextCtx, opts)
				refined := false
				if !opts.DisableSegmentation && !opts.DisableSplit {
					fixedNorm := normalizeKey(fixed)
					if !strings.ContainsRune(fixedNorm, '-') {
						// Prefer dictionary-verified missing hyphen ("ктото" -> "кто-то") over distant edits ("киото")
						if hyph, ok := model.suggestHyphenInsertion(fixedNorm); ok && (len(cands) == 0 || cands[0].Cost >= 0.50) {
							fixed = preserveCase(fixed, hyph.Word)
							refined = true
						} else if sc, ok := model.suggestSplit(fixedNorm, prevCtx, layoutNextCtx, opts); ok {
							allowSplit := sc.hasBigram || sc.score >= 3.0
							if allowSplit && opts.Profile == ProfileSafe && isAllUpperLetters(fixed) && len([]rune(fixed)) <= 10 && (!sc.hasBigram || sc.bigramCnt < 500) {
								allowSplit = false
							}
							if allowSplit && (len(cands) == 0 || (sc.hasBigram && cands[0].Cost >= 0.85) || (sc.hasBigram && sc.bigramCnt >= 500 && sc.score > cands[0].Score+0.5) || (!sc.hasBigram && cands[0].Cost >= 1.05 && sc.score > cands[0].Score)) {
								fixed = preserveCase(fixed, sc.combined)
								nextPrevCtx = normalizeContextToken(sc.w2)
								refined = true
							}
						}
					}
				}
				if !refined && len(cands) > 0 && conf >= 0.78 && !(opts.Profile == ProfileSafe && tied) {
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
			prevRepeatValid = false
			if hasTrailingPunct {
				prevCtxWord = ""
			} else if nextPrevCtx != "" {
				prevCtxWord = nextPrevCtx
			} else {
				prevCtxWord = normalizeContextToken(fixed)
			}
			continue
		}

		// 4. Zero-Harm guardrails before segmentation and typo editing
		if opts.DisableTypos || model == nil {
			recordUnchangedRepeat(tok)
			prevCtxWord = normalizeContextToken(tok.Text)
			continue
		}

		// 4a. Safe 3->1 / 2->1 merge for fragmented words and bound hyphen particles
		if !opts.DisableSegmentation && !opts.DisableMerge && !opts.ByWords && i+1 < len(tokens) && !layoutDecs[i+1].convert {
			if mp, ok := e.tryMergeTokens(model, tokens, i, text, prevCtx, opts, textHasLower, atSentenceStart); ok {
				lastTok := tokens[i+mp.spanTokens-1]
				spanWord := text[tok.ByteStart:lastTok.ByteEnd]
				corrections = append(corrections, Correction{
					Code:       ErrorUnknownWord,
					Kind:       KindMerge,
					Pos:        tok.RunePos,
					Row:        tok.Row,
					Col:        tok.Col,
					Len:        len([]rune(spanWord)),
					ByteStart:  tok.ByteStart,
					ByteEnd:    lastTok.ByteEnd,
					Word:       spanWord,
					Corrected:  mp.corrected,
					Confidence: mp.confidence,
					Candidates: []string{mp.corrected},
				})
				prevRepeatValid = false
				prevCtxWord = normalizeContextToken(mp.corrected)
				i += mp.spanTokens - 1
				continue
			}
		}

		prot := e.isProtected(tok, opts, model)
		if prot != protectNone && prot != protectValidWord {
			recordUnchangedRepeat(tok)
			prevCtxWord = normalizeContextToken(tok.Text)
			continue
		}
		if !isPureCyrillicWord(tok.Text) {
			recordUnchangedRepeat(tok)
			prevCtxWord = normalizeContextToken(tok.Text)
			continue
		}
		// Zero-Harm orthographic case guards:
		// 1) Mixed internal case ("опереЖУ", "МакБук") — stylistic stress or CamelCase name
		if hasMixedInternalCase(tok.Text) {
			recordUnchangedRepeat(tok)
			prevCtxWord = normalizeContextToken(tok.Text)
			continue
		}
		// 2) Mid-sentence TitleCase word or quoted single-word proper title («Сильварис», «Алтима»)
		// in ProfileSafe — proper noun / surname / brand / cultivar name.
		if opts.Profile == ProfileSafe && ((!atSentenceStart && isTitleCaseWord(tok.Text)) || isQuotedSingleTitle(text, tok)) {
			recordUnchangedRepeat(tok)
			prevCtxWord = normalizeContextToken(tok.Text)
			continue
		}
		// 3) Short ALL-CAPS acronym (2..5 runes) inside normal mixed-case text ("РГБ", "МФЦ", "ФНС")
		if opts.Profile == ProfileSafe && textHasLower && isAllUpperLetters(tok.Text) && tok.RuneLen <= 5 {
			recordUnchangedRepeat(tok)
			prevCtxWord = normalizeContextToken(tok.Text)
			continue
		}

		// 5. Conservative real-word contextual disambiguation for rare Layer-2 valid forms
		// (e.g. "лампа 60 ват" -> "лампа 60 ватт", "в метал корпусе" -> "в металл корпусе")
		if prot == protectValidWord {
			if rcands, rconf := model.suggestRealWordContext(tok.Text, prevCtx, nextCtx, opts); len(rcands) > 0 {
				styled := preserveCase(tok.Text, rcands[0].Word)
				if styled != tok.Text {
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
						Corrected:  styled,
						Confidence: rconf,
						Candidates: []string{styled},
						Details:    rcands,
					})
					prevRepeatValid = false
					prevCtxWord = normalizeContextToken(styled)
					continue
				}
			}
			recordUnchangedRepeat(tok)
			prevCtxWord = normalizeContextToken(tok.Text)
			continue
		}

		// 6. Flat-arena SymSpell + contextual bigram reranking + 1->2 split / hyphen segmentation
		cands, conf, tied := model.suggestTypoWithContext(tok.Text, prevCtx, nextCtx, opts)

		var hyphCand Candidate
		hasHyph := false
		var splitCand splitCandidate
		hasSplit := false
		if !opts.DisableSegmentation && !opts.DisableSplit && !strings.ContainsRune(norm, '-') {
			hyphCand, hasHyph = model.suggestHyphenInsertion(norm)
			splitCand, hasSplit = model.suggestSplit(norm, prevCtx, nextCtx, opts)
			// In ProfileSafe, never split short/medium ALL-CAPS brand/code tokens (<= 10 runes,
			// e.g. "СЕВЕРМАКС 5000") without strong written-Russian bigram proof, regardless of
			// whether lowercase text appears elsewhere on the line, while still splitting long
			// glued ALL-CAPS phrases like "КУПИТЬТЕЛЕФОН" (13 runes) and bigram pairs like "НЕЗНАЮ".
			if hasSplit && opts.Profile == ProfileSafe && isAllUpperLetters(tok.Text) && tok.RuneLen <= 10 && (!splitCand.hasBigram || splitCand.bigramCnt < 500) {
				hasSplit = false
			}
		}

		// 6a. Prefer dictionary-verified missing hyphen ("ктото" -> "кто-то", "изза" -> "из-за")
		// over distant 1-word edits ("ктото" -> "киото").
		if hasHyph && (len(cands) == 0 || cands[0].Cost >= 0.50) {
			styled := preserveCase(tok.Text, hyphCand.Word)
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
				Corrected:  styled,
				Confidence: 0.94,
				Candidates: []string{styled},
				Details:    []Candidate{hyphCand},
			})
			prevRepeatValid = false
			prevCtxWord = normalizeContextToken(styled)
			continue
		}

		// 6b. Prefer high-confidence 1->2 split ("купитьтелефон" -> "купить телефон",
		// "вобщем"/"вообщем" -> "в общем", "незнаю" -> "не знаю") when no close 1-word typo beats it.
		chooseSplit := false
		if hasSplit {
			if len(cands) == 0 {
				chooseSplit = true
			} else if splitCand.hasBigram && cands[0].Cost >= 0.85 {
				chooseSplit = true
			} else if splitCand.hasBigram && splitCand.bigramCnt >= 500 && splitCand.score > cands[0].Score+0.5 {
				chooseSplit = true
			} else if !splitCand.hasBigram && cands[0].Cost >= 1.05 && splitCand.score > cands[0].Score {
				chooseSplit = true
			}
		}
		if chooseSplit {
			styled := preserveCase(tok.Text, splitCand.combined)
			sConf := 0.90
			if splitCand.hasBigram {
				sConf = 0.94
			}
			sList := []string{styled}
			for _, c := range cands {
				if len(sList) >= opts.maxCandidates() {
					break
				}
				sList = append(sList, preserveCase(tok.Text, c.Word))
			}
			corrections = append(corrections, Correction{
				Code:       ErrorUnknownWord,
				Kind:       KindSplit,
				Pos:        tok.RunePos,
				Row:        tok.Row,
				Col:        tok.Col,
				Len:        tok.RuneLen,
				ByteStart:  tok.ByteStart,
				ByteEnd:    tok.ByteEnd,
				Word:       tok.Text,
				Corrected:  styled,
				Confidence: sConf,
				Candidates: sList,
				Details: []Candidate{{
					Word:  splitCand.combined,
					Cost:  splitCand.cost,
					Score: splitCand.score,
					Freq:  splitCand.bigramCnt,
				}},
			})
			prevRepeatValid = false
			prevCtxWord = normalizeContextToken(splitCand.w2)
			continue
		}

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
				prevRepeatValid = false
				prevCtxWord = normalizeContextToken(topStyled)
				continue
			}
		}

		recordUnchangedRepeat(tok)
		prevCtxWord = normalizeContextToken(tok.Text)
	}

	if len(corrections) == 0 {
		return Result{Original: text, Corrected: text}
	}

	// Populate UTF-16 code-unit offsets (for JS/WASM/C#/Java consumers) in a single O(len(text)) pass.
	utf16CursorByte := 0
	utf16CursorPos := 0
	for i := range corrections {
		c := &corrections[i]
		if c.ByteStart >= utf16CursorByte && c.ByteStart <= len(text) {
			utf16CursorPos += countUTF16CodeUnits(text[utf16CursorByte:c.ByteStart])
			utf16CursorByte = c.ByteStart
		} else if c.ByteStart >= 0 && c.ByteStart <= len(text) {
			utf16CursorPos = countUTF16CodeUnits(text[:c.ByteStart])
			utf16CursorByte = c.ByteStart
		}
		c.UTF16Pos = utf16CursorPos
		if c.ByteEnd >= c.ByteStart && c.ByteEnd <= len(text) {
			c.UTF16Len = countUTF16CodeUnits(text[c.ByteStart:c.ByteEnd])
		} else {
			c.UTF16Len = countUTF16CodeUnits(c.Word)
		}
		c.InVocab = e.inVocabWithModel(model, c.Word)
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

// repeatWordCore strips outer non-word punctuation retained by the tokenizer for layout detection
// (e.g. "Parfum," -> "Parfum") while preserving internal hyphens/apostrophes and trailing +/#
// on letter-bearing tokens ("C++", "C#"). Returns ok=false if no letter rune remains (skips "100 100").
func repeatWordCore(tok token) (start, end int, core string, leftRunes int, ok bool) {
	s := tok.Text
	l := 0
	for l < len(s) {
		r, sz := utf8.DecodeRuneInString(s[l:])
		if isWordCoreRune(r) {
			break
		}
		l += sz
		leftRunes++
	}
	if l >= len(s) {
		return 0, 0, "", 0, false
	}
	hasLetter := false
	for _, r := range s[l:] {
		if unicode.IsLetter(r) {
			hasLetter = true
			break
		}
	}
	if !hasLetter {
		return 0, 0, "", 0, false
	}
	rEnd := len(s)
	for rEnd > l {
		r, sz := utf8.DecodeLastRuneInString(s[l:rEnd])
		if isWordContinuationRune(r) || r == '+' || r == '#' {
			break
		}
		rEnd -= sz
	}
	if rEnd <= l {
		return 0, 0, "", 0, false
	}
	return tok.ByteStart + l, tok.ByteStart + rEnd, s[l:rEnd], leftRunes, true
}

func isHorizontalSpaceOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r != ' ' && r != '\t' && r != '\u00a0' {
			return false
		}
	}
	return true
}

func equalRepeatWords(a, b string) bool {
	if strings.ContainsRune(a, '\u2011') {
		a = strings.ReplaceAll(a, "\u2011", "-")
	}
	if strings.ContainsRune(b, '\u2011') {
		b = strings.ReplaceAll(b, "\u2011", "-")
	}
	return strings.EqualFold(a, b)
}

func countUTF16CodeUnits(s string) int {
	units := 0
	for i := 0; i < len(s); {
		r, sz := utf8.DecodeRuneInString(s[i:])
		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
		i += sz
	}
	return units
}

// FixBatch processes a slice of texts concurrently across workers goroutines using default engine options.
// If workers <= 0, defaults to 1 for small batches and runtime.GOMAXPROCS(0) (capped at 16) for larger batches.
func (e *Engine) FixBatch(texts []string, workers int) []string {
	return e.FixBatchWithOptions(texts, e.opts, workers)
}

// FixBatchWithOptions processes a slice of texts concurrently across workers goroutines with explicit Options.
func (e *Engine) FixBatchWithOptions(texts []string, opts Options, workers int) []string {
	return runParallelStrings(texts, workers, func(s string) string {
		return e.FixWithOptions(s, opts)
	})
}

// FixLayoutBatch fixes EN↔RU keyboard layout across a slice of texts concurrently.
func (e *Engine) FixLayoutBatch(texts []string, workers int) []string {
	return runParallelStrings(texts, workers, e.FixLayout)
}

// CheckBatchWithOptions runs structured CheckWithOptions concurrently across a slice of texts
// in deterministic input order (designed for batch HTTP API endpoints and large pipelines).
func (e *Engine) CheckBatchWithOptions(texts []string, opts Options, workers int) []Result {
	n := len(texts)
	out := make([]Result, n)
	if n == 0 {
		return out
	}
	wCount := resolveBatchWorkers(n, workers)
	if wCount == 1 {
		for i, t := range texts {
			out[i] = e.CheckWithOptions(t, opts)
		}
		return out
	}
	var wg sync.WaitGroup
	chunk := (n + wCount - 1) / wCount
	for w := 0; w < wCount; w++ {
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
				out[i] = e.CheckWithOptions(texts[i], opts)
			}
		}(start, end)
	}
	wg.Wait()
	return out
}

func writeHashUint64(h hash.Hash, v uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	_, _ = h.Write(b[:])
}

func writeHashBool(h hash.Hash, v bool) {
	if v {
		_, _ = h.Write([]byte{1})
	} else {
		_, _ = h.Write([]byte{0})
	}
}

func writeHashStr(h hash.Hash, s string) {
	writeHashUint64(h, uint64(len(s)))
	_, _ = io.WriteString(h, s)
}

// Fingerprint returns a deterministic SHA-256 hex digest capturing the active engine version,
// every default Option field, model manifest metadata, canonical content digests of all loaded
// model tables (even without a manifest or with incremental LoadTable overlays), and active
// whitelist/overrides layers using unambiguous length-prefixed framing.
// Safe to use as a standalone cache key in HTTP API responses and downstream batch pipelines.
func (e *Engine) Fingerprint() string {
	snap := e.loadSnapshot()
	h := sha256.New()

	// Domain tag & engine contract
	writeHashStr(h, "ruspell-fp-v2")
	writeHashStr(h, Version)
	writeHashUint64(h, uint64(ABIVersion))
	writeHashUint64(h, uint64(ModelSchemaVersion))

	// All default Options fields affecting Check/Fix behavior
	o := e.opts
	writeHashUint64(h, uint64(o.Profile))
	writeHashBool(h, o.DisableLayout)
	writeHashBool(h, o.DisableRUToENLayout)
	writeHashBool(h, o.DisableTypos)
	writeHashBool(h, o.DisableBigrams)
	writeHashBool(h, o.DisableRealWordContext)
	writeHashBool(h, o.DisableSegmentation)
	writeHashBool(h, o.DisableSplit)
	writeHashBool(h, o.DisableMerge)
	writeHashBool(h, o.DisableOverrides)
	writeHashBool(h, o.CheckDigits)
	writeHashBool(h, o.CheckURLs)
	writeHashBool(h, o.CheckRomanNumerals)
	writeHashBool(h, o.IgnoreUppercase)
	writeHashBool(h, o.IgnoreLatin)
	writeHashBool(h, o.IgnoreCapitalization)
	writeHashBool(h, o.FindRepeatWords)
	writeHashBool(h, o.ByWords)
	writeHashUint64(h, uint64(o.maxCandidates()))

	// Manifest metadata (when present)
	hasManifest := snap != nil && snap.manifest != nil
	writeHashBool(h, hasManifest)
	if hasManifest {
		m := snap.manifest
		writeHashUint64(h, uint64(m.SchemaVersion))
		writeHashStr(h, m.ModelVersion)
		writeHashStr(h, m.EngineMinVersion)

		fileKeys := make([]string, 0, len(m.Files))
		for k := range m.Files {
			fileKeys = append(fileKeys, k)
		}
		sort.Strings(fileKeys)
		writeHashUint64(h, uint64(len(fileKeys)))
		for _, k := range fileKeys {
			writeHashStr(h, k)
			writeHashStr(h, m.Files[k])
		}

		cntKeys := make([]string, 0, len(m.Counts))
		for k := range m.Counts {
			cntKeys = append(cntKeys, k)
		}
		sort.Strings(cntKeys)
		writeHashUint64(h, uint64(len(cntKeys)))
		for _, k := range cntKeys {
			writeHashStr(h, k)
			writeHashUint64(h, uint64(m.Counts[k]))
		}

		shaKeys := make([]string, 0, len(m.SHA256))
		for k := range m.SHA256 {
			shaKeys = append(shaKeys, k)
		}
		sort.Strings(shaKeys)
		writeHashUint64(h, uint64(len(shaKeys)))
		for _, k := range shaKeys {
			writeHashStr(h, k)
			writeHashStr(h, m.SHA256[k])
		}
	}

	// Canonical content digests of every active model table (covers manifest-less & LoadTable overlays)
	hasModel := snap != nil && snap.model != nil
	writeHashBool(h, hasModel)
	if hasModel {
		m := snap.model
		writeHashBool(h, m.words != nil)
		if m.words != nil {
			writeHashUint64(h, uint64(m.words.Len()))
			_, _ = h.Write(m.words.contentDigest[:])
		}
		writeHashBool(h, m.validSet != nil)
		if m.validSet != nil {
			writeHashUint64(h, uint64(m.validSet.Len()))
			_, _ = h.Write(m.validSet.contentDigest[:])
		}
		writeHashBool(h, m.bigrams != nil)
		if m.bigrams != nil {
			writeHashUint64(h, uint64(m.bigrams.Len()))
			_, _ = h.Write(m.bigrams.contentDigest[:])
		}
	}

	// Active whitelist layer (length-prefixed, sorted)
	wl := make([]string, 0, len(e.whitelist))
	for k := range e.whitelist {
		wl = append(wl, k)
	}
	sort.Strings(wl)
	writeHashUint64(h, uint64(len(wl)))
	for _, w := range wl {
		writeHashStr(h, w)
	}

	// Active overrides layer (length-prefixed, sorted)
	okeys := make([]string, 0, len(e.overrides))
	for k := range e.overrides {
		okeys = append(okeys, k)
	}
	sort.Strings(okeys)
	writeHashUint64(h, uint64(len(okeys)))
	for _, k := range okeys {
		writeHashStr(h, k)
		writeHashStr(h, e.overrides[k])
	}

	return hex.EncodeToString(h.Sum(nil))
}

func resolveBatchWorkers(n, workers int) int {
	if workers <= 0 {
		if n < 256 {
			workers = 1
		} else {
			workers = runtime.GOMAXPROCS(0)
			if workers < 1 {
				workers = 1
			}
			if workers > 16 {
				workers = 16
			}
		}
	}
	if workers > 256 {
		workers = 256
	}
	if workers == 1 || n < 64 {
		return 1
	}
	if workers > n {
		return n
	}
	return workers
}

func runParallelStrings(texts []string, workers int, fn func(string) string) []string {
	n := len(texts)
	out := make([]string, n)
	if n == 0 {
		return out
	}
	wCount := resolveBatchWorkers(n, workers)
	if wCount == 1 {
		for i, t := range texts {
			out[i] = fn(t)
		}
		return out
	}

	var wg sync.WaitGroup
	chunk := (n + wCount - 1) / wCount
	for w := 0; w < wCount; w++ {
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
				out[i] = fn(texts[i])
			}
		}(start, end)
	}
	wg.Wait()
	return out
}
