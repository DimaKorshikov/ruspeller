/*
 * libruspell.h — Stable C-ABI (ABI=1) for ruspell.
 *
 * Contract:
 *   - Append-only within the same RUSPELL_ABI_VERSION (1).
 *   - Always check ruspell_abi_version() == RUSPELL_ABI_VERSION before calling other functions.
 *   - All input buffers take explicit (ptr, len) pairs and preserve embedded NUL ('\0') bytes
 *     in text operations. File-path arguments reject embedded NUL bytes.
 *   - All heap-allocated output buffers returned by ruspell_* MUST be freed via ruspell_free_str().
 *     Every returned output buffer also has a trailing '\0' byte beyond *out_len for C convenience.
 *   - Engine handles (int64_t > 0) are thread-safe for concurrent fix/layout/check/batch calls.
 *     ruspell_free_engine(handle) is idempotent and safe under concurrent readers.
 *   - ruspell_last_error() returns a thread-local diagnostic message for the most recent
 *     ruspell_* call on the calling OS thread (cleared on the next successful call on that thread).
 *     Always inspect the returned status code (RUSPELL_OK / RUSPELL_ERR_*) directly.
 *   - Go CGO fork safety: do NOT call any ruspell_* function in a child process after os.fork()
 *     if libruspell was already loaded in the parent process; use spawn or load after fork.
 *
 * License: MIT (source code). See LICENSE and THIRD_PARTY_LICENSES.
 */
#ifndef LIBRUSPELL_H
#define LIBRUSPELL_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

/* ABI and status codes */
#define RUSPELL_ABI_VERSION 1

#define RUSPELL_OK                 0
#define RUSPELL_ERR_INVALID_HANDLE (-1)
#define RUSPELL_ERR_INVALID_ARG    (-2)
#define RUSPELL_ERR_LOAD           (-3)
#define RUSPELL_ERR_UTF8           (-4)
#define RUSPELL_ERR_IO             (-5)
#define RUSPELL_ERR_INTERNAL       (-6)

/* Bitmask flags for opt_flags (0 = ProfileSafe with all default Zero-Harm rules enabled) */
#define RUSPELL_OPT_PROFILE_BALANCED          ((uint64_t)1ULL << 0)
#define RUSPELL_OPT_DISABLE_LAYOUT            ((uint64_t)1ULL << 1)
#define RUSPELL_OPT_DISABLE_RU_TO_EN_LAYOUT   ((uint64_t)1ULL << 2)
#define RUSPELL_OPT_DISABLE_TYPOS             ((uint64_t)1ULL << 3)
#define RUSPELL_OPT_DISABLE_BIGRAMS           ((uint64_t)1ULL << 4)
#define RUSPELL_OPT_DISABLE_REAL_WORD_CONTEXT ((uint64_t)1ULL << 5)
#define RUSPELL_OPT_DISABLE_SEGMENTATION      ((uint64_t)1ULL << 6)
#define RUSPELL_OPT_DISABLE_SPLIT             ((uint64_t)1ULL << 7)
#define RUSPELL_OPT_DISABLE_MERGE             ((uint64_t)1ULL << 8)
#define RUSPELL_OPT_BY_WORDS                  ((uint64_t)1ULL << 9)
#define RUSPELL_OPT_CHECK_DIGITS              ((uint64_t)1ULL << 10)
#define RUSPELL_OPT_CHECK_URLS                ((uint64_t)1ULL << 11)
#define RUSPELL_OPT_CHECK_ROMAN_NUMERALS      ((uint64_t)1ULL << 12)
#define RUSPELL_OPT_IGNORE_UPPERCASE          ((uint64_t)1ULL << 13)
#define RUSPELL_OPT_IGNORE_LATIN              ((uint64_t)1ULL << 14)
#define RUSPELL_OPT_FIND_REPEAT_WORDS         ((uint64_t)1ULL << 15)

/* Version, error, and memory management */
int   ruspell_abi_version(void);
char *ruspell_version(void);
char *ruspell_last_error(void);
void  ruspell_free_str(void *ptr);

/* Engine lifecycle (returns handle > 0 on success, 0 on error) */
int64_t ruspell_new(void);
int64_t ruspell_load(const char *model_dir, size_t dir_len);
void    ruspell_free_engine(int64_t handle);

/* Zero-copy overlays sharing heavy read-only model arenas (returns new handle > 0, or 0 on error) */
int64_t ruspell_with_options(int64_t handle, uint64_t opt_flags);
int64_t ruspell_with_whitelist(int64_t handle, const char *words_newline, size_t words_len);
int64_t ruspell_with_whitelist_file(int64_t handle, const char *path, size_t path_len);
int64_t ruspell_with_overrides_json(int64_t handle, const char *json_buf, size_t json_len);
int64_t ruspell_with_overrides_file(int64_t handle, const char *path, size_t path_len);

/* Engine introspection (stats + manifest + version metadata as UTF-8 JSON) */
int ruspell_stats_json(int64_t handle, char **out_json, size_t *out_len);

/*
 * Check whether a single UTF-8 word is known to the loaded model (unigrams, valid_words
 * compact 48-bit fingerprint protective filter, standard single-letter Russian function words)
 * or the active whitelist. Empty strings, multi-word inputs with internal whitespace, and
 * strings containing embedded NUL bytes return 0.
 * Returns 1 if in vocabulary, 0 if out-of-vocabulary, or a negative RUSPELL_ERR_* code on error.
 */
int ruspell_in_vocab(
    int64_t handle,
    const char *word,
    size_t word_len
);

/* Single-text operations (preserve embedded NUL bytes; reject invalid UTF-8 with RUSPELL_ERR_UTF8) */
int ruspell_fix(
    int64_t handle,
    const char *text,
    size_t text_len,
    uint64_t opt_flags,
    char **out_ptr,
    size_t *out_len
);

int ruspell_fix_layout(
    int64_t handle,
    const char *text,
    size_t text_len,
    char **out_ptr,
    size_t *out_len
);

int ruspell_check_json(
    int64_t handle,
    const char *text,
    size_t text_len,
    uint64_t opt_flags,
    char **out_json,
    size_t *out_len
);

/*
 * High-throughput binary length-prefixed batch framing:
 *   Input  buffer: [uint32_le count] followed by count * ([uint32_le byte_len][utf8 bytes])
 *   Output buffer: same binary layout with corrected UTF-8 strings in identical order.
 *
 * Lossless for multiline texts ('\n'), tabs ('\t'), emoji, and embedded NUL ('\0') bytes.
 * workers <= 0 selects Go default parallelism (1 for small batches, up to GOMAXPROCS/16 for large).
 */
int ruspell_fix_batch_framed(
    int64_t handle,
    const char *framed_in,
    size_t in_len,
    uint64_t opt_flags,
    int workers,
    char **out_ptr,
    size_t *out_len
);

int ruspell_fix_layout_batch_framed(
    int64_t handle,
    const char *framed_in,
    size_t in_len,
    int workers,
    char **out_ptr,
    size_t *out_len
);

/*
 * Streaming parallel TSV file processor in pure Go (bounded memory window, deterministic order).
 * Writes atomically via a sibling temporary file and replaces out_path only after full success,
 * preserving any pre-existing out_path on read/UTF-8/write errors.
 * Refuses to overwrite in_path when out_path resolves to the same file (os.SameFile).
 * workers <= 0 selects Go default parallelism (up to min(GOMAXPROCS, 8)).
 * Writes processed row count and changed row count to out_rows/out_changed when non-NULL.
 */
int ruspell_fix_tsv_file(
    int64_t handle,
    const char *in_path,
    size_t in_len,
    const char *out_path,
    size_t out_len,
    int col,
    uint64_t opt_flags,
    int workers,
    int keep_orig,
    int64_t *out_rows,
    int64_t *out_changed
);

#ifdef __cplusplus
}
#endif

#endif /* LIBRUSPELL_H */
