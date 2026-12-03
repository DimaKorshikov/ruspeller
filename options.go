package ruspell

// Profile controls the trade-off between precision (Zero-Harm) and recall.
type Profile uint8

const (
	// ProfileSafe prioritizes Zero-Harm (minimum false positives).
	// Known valid dictionary words, whitelisted tokens, and exact candidate ties
	// are never auto-altered.
	ProfileSafe Profile = iota

	// ProfileBalanced allows slightly broader typo recovery on unknown words while
	// still protecting known valid dictionary words (in unigram v0.1), brands, and
	// technical tokens.
	ProfileBalanced
)

// String returns the human-readable profile name.
func (p Profile) String() string {
	switch p {
	case ProfileBalanced:
		return "balanced"
	default:
		return "safe"
	}
}

// ErrorCode classifies a reported issue in Check results.
// Codes 1..4 intentionally align with classic Yandex.Speller error codes
// for straightforward migration.
type ErrorCode int

const (
	ErrorUnknownWord    ErrorCode = 1
	ErrorRepeatWord     ErrorCode = 2
	ErrorCapitalization ErrorCode = 3
	ErrorTooManyErrors  ErrorCode = 4
)

// CorrectionKind explains why ruspell proposed a change.
type CorrectionKind string

const (
	KindTypo     CorrectionKind = "typo"
	KindLayout   CorrectionKind = "layout"
	KindSplit    CorrectionKind = "split"
	KindMerge    CorrectionKind = "merge"
	KindRepeat   CorrectionKind = "repeat"
	KindOverride CorrectionKind = "override"
)

// Bitmask constants compatible with classic Speller API flags.
const (
	OptIgnoreUppercase      = 1
	OptIgnoreDigits         = 2
	OptIgnoreURLs           = 4
	OptFindRepeatWords      = 8
	OptIgnoreLatin          = 16
	OptByWords              = 256
	OptIgnoreCapitalization = 512
	OptIgnoreRomanNumerals  = 2048
)

// Options configures correction behavior.
// The zero value Options{} is the Zero-Harm default: layout fixing (EN->RU and
// conservative RU->EN) and typo correction are active, while URLs, emails,
// alphanumeric codes/digits, and Roman numerals are protected automatically.
type Options struct {
	Profile Profile

	// DisableLayout turns off EN↔RU keyboard layout detection and repair.
	DisableLayout bool

	// DisableRUToENLayout turns off automatic RU->EN layout repair while keeping EN->RU active.
	DisableRUToENLayout bool

	// DisableTypos turns off SymSpell typo correction.
	DisableTypos bool

	// DisableBigrams turns off contextual bigram reranking and real-word disambiguation.
	DisableBigrams bool

	// DisableRealWordContext turns off contextual disambiguation of rare valid Layer-2 words
	// while keeping bigram reranking for OOV typos active.
	DisableRealWordContext bool

	// DisableSegmentation turns off both 1->2 splitting (including hyphen insertion) and 2->1/3->1 merging.
	DisableSegmentation bool

	// DisableSplit turns off 1->2 word splitting and missing-hyphen insertion while keeping merges active.
	DisableSplit bool

	// DisableMerge turns off 2->1 and 3->1 word merging while keeping splits active.
	DisableMerge bool

	// DisableOverrides skips user WithOverrides replacements (used internally by FixLayout).
	DisableOverrides bool

	// CheckDigits disables the default Zero-Harm protection for tokens containing digits.
	CheckDigits bool

	// CheckURLs disables the default Zero-Harm protection for URLs, emails, and filenames.
	CheckURLs bool

	// CheckRomanNumerals disables the default Zero-Harm protection for Roman numerals (I, II, XVII).
	CheckRomanNumerals bool

	// IgnoreUppercase skips words written entirely in UPPERCASE (e.g. acronyms).
	IgnoreUppercase bool

	// IgnoreLatin skips pure-Latin words (neither EN->RU layout conversion nor spelling edits).
	IgnoreLatin bool

	// IgnoreCapitalization is accepted for Speller bitmask compatibility
	// (v0.1.x does not emit ErrorCapitalization warnings).
	IgnoreCapitalization bool

	// FindRepeatWords highlights consecutive duplicate words (e.g. "на на Кипр").
	FindRepeatWords bool

	// ByWords disables multi-token clause context (useful for standalone keyword lists).
	ByWords bool

	// MaxCandidates caps the number of returned suggestions per correction (0 -> default 5).
	MaxCandidates int
}

// OptionsFromSpellerMask converts a classic bitmask (sum of Opt* flags) into Options.
func OptionsFromSpellerMask(mask int) Options {
	return Options{
		CheckDigits:          mask&OptIgnoreDigits == 0,
		CheckURLs:            mask&OptIgnoreURLs == 0,
		CheckRomanNumerals:   mask&OptIgnoreRomanNumerals == 0,
		IgnoreUppercase:      mask&OptIgnoreUppercase != 0,
		IgnoreLatin:          mask&OptIgnoreLatin != 0,
		IgnoreCapitalization: mask&OptIgnoreCapitalization != 0,
		FindRepeatWords:      mask&OptFindRepeatWords != 0,
		ByWords:              mask&OptByWords != 0,
	}
}

func (o Options) maxCandidates() int {
	if o.MaxCandidates <= 0 {
		return 5
	}
	return o.MaxCandidates
}

// Candidate represents a scored spelling suggestion.
type Candidate struct {
	Word  string  `json:"word"`
	Cost  float64 `json:"cost"`
	Score float64 `json:"score"`
	Freq  uint32  `json:"freq"`
}

// Correction describes a single detected issue and suggested replacement.
type Correction struct {
	Code       ErrorCode      `json:"code"`
	Kind       CorrectionKind `json:"kind"`
	Pos        int            `json:"pos"`
	Row        int            `json:"row"`
	Col        int            `json:"col"`
	Len        int            `json:"len"`
	ByteStart  int            `json:"byte_start"`
	ByteEnd    int            `json:"byte_end"`
	UTF16Pos   int            `json:"utf16_pos"`
	UTF16Len   int            `json:"utf16_len"`
	Word       string         `json:"word"`
	Corrected  string         `json:"corrected"`
	Confidence float64        `json:"confidence"`
	InVocab    bool           `json:"in_vocab"`
	Candidates []string       `json:"s"`
	Details    []Candidate    `json:"details,omitempty"`
}

// Result is the structured output of Check / CheckWithOptions.
type Result struct {
	Original    string       `json:"original"`
	Corrected   string       `json:"corrected"`
	Changed     bool         `json:"changed"`
	Corrections []Correction `json:"corrections"`
}

// Stats reports loaded model and overlay counts.
type Stats struct {
	ValidWords   int    `json:"valid_words"`
	Unigrams     int    `json:"unigrams"`
	Bigrams      int    `json:"bigrams,omitempty"`
	DeleteKeys   int    `json:"delete_keys"`
	Whitelist    int    `json:"whitelist"`
	Overrides    int    `json:"overrides"`
	ModelVersion string `json:"model_version,omitempty"`
}

// Manifest describes a versioned frequency/dictionary model bundle (model/manifest.json).
type Manifest struct {
	SchemaVersion    int               `json:"schema_version"`
	ModelVersion     string            `json:"model_version"`
	EngineMinVersion string            `json:"engine_min_version"`
	Files            map[string]string `json:"files"`
	Counts           map[string]int    `json:"counts"`
	SHA256           map[string]string `json:"sha256"`
}
