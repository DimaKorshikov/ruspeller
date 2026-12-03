// Package main builds a C-shared library (`libruspell.so` / `libruspell.dylib` / `ruspell.dll`)
// providing the stable C-ABI (ABIVersion=1) declared in capi/libruspell.h.
//
// Build:
//
//	go build -trimpath -buildmode=c-shared -ldflags="-s -w" -o python/ruspell/libruspell.so ./capi
package main

/*
#include <stdlib.h>
#include <stdint.h>
#include <stddef.h>
#include <string.h>

#if defined(_WIN32)
#if !defined(_WIN32_WINNT) || _WIN32_WINNT < 0x0600
#undef _WIN32_WINNT
#define _WIN32_WINNT 0x0600
#endif
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>

// Avoid _Thread_local/__thread on Windows (MinGW-w64 emits emutls calls that import
// libwinpthread-1.dll dynamically). Use native Win32 Fiber-Local Storage (kernel32.dll:
// InitOnceExecuteOnce + FlsAlloc + HeapAlloc/HeapFree) so ruspell.dll stays completely
// self-contained without MinGW/MSYS runtime DLLs, supports unlimited concurrent threads
// without eviction, automatically frees each thread's buffer on thread exit (no DllMain
// conflict with Go's c-shared runtime), and guarantees fresh threads always start empty
// even if the OS reuses a numeric TID.
static INIT_ONCE ruspell_fls_once = INIT_ONCE_STATIC_INIT;
static DWORD ruspell_fls_index = FLS_OUT_OF_INDEXES;

static VOID WINAPI ruspell_fls_cleanup(PVOID ptr) {
    if (ptr != NULL) {
        HeapFree(GetProcessHeap(), 0, ptr);
    }
}

static BOOL CALLBACK ruspell_fls_init_once(PINIT_ONCE once, PVOID param, PVOID *ctx) {
    (void)once;
    (void)param;
    (void)ctx;
    ruspell_fls_index = FlsAlloc(ruspell_fls_cleanup);
    return (ruspell_fls_index != FLS_OUT_OF_INDEXES) ? TRUE : FALSE;
}

static DWORD ruspell_ensure_fls_index(void) {
    if (!InitOnceExecuteOnce(&ruspell_fls_once, ruspell_fls_init_once, NULL, NULL)) {
        return FLS_OUT_OF_INDEXES;
    }
    return ruspell_fls_index;
}

static void ruspell_set_tls_err(const char *msg, size_t n) {
    DWORD idx = ruspell_ensure_fls_index();
    if (idx == FLS_OUT_OF_INDEXES) {
        return;
    }
    char *buf = (char *)FlsGetValue(idx);
    if (msg == NULL || n == 0) {
        if (buf != NULL) {
            buf[0] = '\0';
        }
        return;
    }
    if (buf == NULL) {
        buf = (char *)HeapAlloc(GetProcessHeap(), 0, 1024);
        if (buf == NULL) {
            return;
        }
        if (!FlsSetValue(idx, buf)) {
            HeapFree(GetProcessHeap(), 0, buf);
            return;
        }
    }
    if (n >= 1024) {
        n = 1023;
    }
    memcpy(buf, msg, n);
    buf[n] = '\0';
}

static size_t ruspell_copy_tls_err(char *dst, size_t cap) {
    if (dst == NULL || cap == 0) {
        return 0;
    }
    DWORD idx = ruspell_ensure_fls_index();
    if (idx == FLS_OUT_OF_INDEXES) {
        dst[0] = '\0';
        return 0;
    }
    const char *buf = (const char *)FlsGetValue(idx);
    if (buf == NULL || buf[0] == '\0') {
        dst[0] = '\0';
        return 0;
    }
    size_t n = strlen(buf);
    if (n >= cap) {
        n = cap - 1;
    }
    if (n > 0) {
        memcpy(dst, buf, n);
    }
    dst[n] = '\0';
    return n;
}
#else
#if defined(__STDC_VERSION__) && __STDC_VERSION__ >= 201112L
#define RUSPELL_TLS _Thread_local
#else
#define RUSPELL_TLS __thread
#endif

static RUSPELL_TLS char ruspell_tls_err[1024];

static void ruspell_set_tls_err(const char *msg, size_t n) {
    if (msg == NULL || n == 0) {
        ruspell_tls_err[0] = '\0';
        return;
    }
    if (n >= sizeof(ruspell_tls_err)) {
        n = sizeof(ruspell_tls_err) - 1;
    }
    memcpy(ruspell_tls_err, msg, n);
    ruspell_tls_err[n] = '\0';
}

static size_t ruspell_copy_tls_err(char *dst, size_t cap) {
    if (dst == NULL || cap == 0) {
        return 0;
    }
    size_t n = strlen(ruspell_tls_err);
    if (n >= cap) {
        n = cap - 1;
    }
    if (n > 0) {
        memcpy(dst, ruspell_tls_err, n);
    }
    dst[n] = '\0';
    return n;
}
#endif
*/
import "C"

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
	"unsafe"

	"github.com/DimaKorshikov/ruspeller"
)

const (
	statusOK            = 0
	statusInvalidHandle = -1
	statusInvalidArg    = -2
	statusLoadErr       = -3
	statusUTF8Err       = -4
	statusIOErr         = -5
	statusInternalErr   = -6

	maxSingleInputBytes = 64 << 20  // 64 MiB per single call (prevents C.int overflow & OOM)
	maxBatchInputBytes  = 256 << 20 // 256 MiB per framed batch chunk
	maxPathBytes        = 4096
	maxBatchItems       = 2_000_000
	maxTSVLineBytes     = 4 << 20 // 4 MiB per TSV line
	maxWorkersCap       = 256

	optProfileBalanced        uint64 = 1 << 0
	optDisableLayout          uint64 = 1 << 1
	optDisableRUToENLayout    uint64 = 1 << 2
	optDisableTypos           uint64 = 1 << 3
	optDisableBigrams         uint64 = 1 << 4
	optDisableRealWordContext uint64 = 1 << 5
	optDisableSegmentation    uint64 = 1 << 6
	optDisableSplit           uint64 = 1 << 7
	optDisableMerge           uint64 = 1 << 8
	optByWords                uint64 = 1 << 9
	optCheckDigits            uint64 = 1 << 10
	optCheckURLs              uint64 = 1 << 11
	optCheckRomanNumerals     uint64 = 1 << 12
	optIgnoreUppercase        uint64 = 1 << 13
	optIgnoreLatin            uint64 = 1 << 14
	optFindRepeatWords        uint64 = 1 << 15
	optAllKnownMask           uint64 = (1 << 16) - 1
)

var (
	handlesMu sync.RWMutex
	handles   = map[int64]*ruspell.Engine{}
	nextID    int64
	probeSeq  uint64
)

func setErr(err error) {
	if err == nil {
		C.ruspell_set_tls_err(nil, 0)
		return
	}
	s := err.Error()
	if len(s) == 0 {
		C.ruspell_set_tls_err(nil, 0)
		return
	}
	b := []byte(s)
	C.ruspell_set_tls_err((*C.char)(unsafe.Pointer(&b[0])), C.size_t(len(b)))
}

func registerEngine(eng *ruspell.Engine) int64 {
	id := atomic.AddInt64(&nextID, 1)
	handlesMu.Lock()
	handles[id] = eng
	handlesMu.Unlock()
	return id
}

func lookupEngine(h int64) *ruspell.Engine {
	if h <= 0 {
		return nil
	}
	handlesMu.RLock()
	eng := handles[h]
	handlesMu.RUnlock()
	return eng
}

func clearOut(outPtr **C.char, outLen *C.size_t) {
	if outPtr != nil {
		*outPtr = nil
	}
	if outLen != nil {
		*outLen = 0
	}
}

// allocCBytes allocates a C heap buffer of len(b)+1 bytes, copies b verbatim (preserving
// embedded NUL bytes), appends a trailing NUL terminator, and writes to *outPtr / *outLen.
func allocCBytes(b []byte, outPtr **C.char, outLen *C.size_t) int {
	if outPtr == nil || outLen == nil {
		setErr(errors.New("output pointer and length must not be NULL"))
		return statusInvalidArg
	}
	n := len(b)
	raw := C.malloc(C.size_t(n + 1))
	if raw == nil {
		clearOut(outPtr, outLen)
		setErr(errors.New("out of memory allocating C output buffer"))
		return statusInternalErr
	}
	dst := unsafe.Slice((*byte)(raw), n+1)
	copy(dst[:n], b)
	dst[n] = 0
	*outPtr = (*C.char)(raw)
	*outLen = C.size_t(n)
	return statusOK
}

func allocCString(s string, outPtr **C.char, outLen *C.size_t) int {
	if outPtr == nil || outLen == nil {
		setErr(errors.New("output pointer and length must not be NULL"))
		return statusInvalidArg
	}
	n := len(s)
	raw := C.malloc(C.size_t(n + 1))
	if raw == nil {
		clearOut(outPtr, outLen)
		setErr(errors.New("out of memory allocating C output string"))
		return statusInternalErr
	}
	dst := unsafe.Slice((*byte)(raw), n+1)
	copy(dst[:n], s)
	dst[n] = 0
	*outPtr = (*C.char)(raw)
	*outLen = C.size_t(n)
	return statusOK
}

func readInputBytes(ptr *C.char, length C.size_t, maxBytes int) ([]byte, int) {
	if length == 0 {
		return nil, statusOK
	}
	if ptr == nil {
		setErr(errors.New("input pointer is NULL with non-zero length"))
		return nil, statusInvalidArg
	}
	if length > C.size_t(maxBytes) {
		setErr(fmt.Errorf("input length %d exceeds limit %d bytes", uint64(length), maxBytes))
		return nil, statusInvalidArg
	}
	b := C.GoBytes(unsafe.Pointer(ptr), C.int(length))
	return b, statusOK
}

func readPathArg(ptr *C.char, length C.size_t) (string, int) {
	raw, st := readInputBytes(ptr, length, maxPathBytes)
	if st != statusOK {
		return "", st
	}
	if len(raw) == 0 {
		setErr(errors.New("path must not be empty"))
		return "", statusInvalidArg
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		setErr(errors.New("path must not contain embedded NUL bytes"))
		return "", statusInvalidArg
	}
	if !utf8.Valid(raw) {
		setErr(errors.New("path is not valid UTF-8"))
		return "", statusUTF8Err
	}
	return string(raw), statusOK
}

func optionsFromFlags(flags uint64) (ruspell.Options, error) {
	if flags&^optAllKnownMask != 0 {
		return ruspell.Options{}, fmt.Errorf("unknown opt_flags bits: 0x%x", flags&^optAllKnownMask)
	}
	opts := ruspell.Options{
		Profile:                ruspell.ProfileSafe,
		DisableLayout:          flags&optDisableLayout != 0,
		DisableRUToENLayout:    flags&optDisableRUToENLayout != 0,
		DisableTypos:           flags&optDisableTypos != 0,
		DisableBigrams:         flags&optDisableBigrams != 0,
		DisableRealWordContext: flags&optDisableRealWordContext != 0,
		DisableSegmentation:    flags&optDisableSegmentation != 0,
		DisableSplit:           flags&optDisableSplit != 0,
		DisableMerge:           flags&optDisableMerge != 0,
		ByWords:                flags&optByWords != 0,
		CheckDigits:            flags&optCheckDigits != 0,
		CheckURLs:              flags&optCheckURLs != 0,
		CheckRomanNumerals:     flags&optCheckRomanNumerals != 0,
		IgnoreUppercase:        flags&optIgnoreUppercase != 0,
		IgnoreLatin:            flags&optIgnoreLatin != 0,
		FindRepeatWords:        flags&optFindRepeatWords != 0,
	}
	if flags&optProfileBalanced != 0 {
		opts.Profile = ruspell.ProfileBalanced
	}
	return opts, nil
}

func parseHex4(s string) (uint16, bool) {
	if len(s) < 4 {
		return 0, false
	}
	var v uint16
	for i := 0; i < 4; i++ {
		c := s[i]
		var d uint16
		switch {
		case c >= '0' && c <= '9':
			d = uint16(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint16(c-'A') + 10
		default:
			return 0, false
		}
		v = (v << 4) | d
	}
	return v, true
}

func hasLoneJSONSurrogate(s string) bool {
	inStr := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !inStr {
			if c == '"' {
				inStr = true
			}
			continue
		}
		if c == '"' {
			inStr = false
			continue
		}
		if c == '\\' {
			if i+1 >= len(s) {
				return false
			}
			if s[i+1] == 'u' && i+6 <= len(s) {
				if code, ok := parseHex4(s[i+2 : i+6]); ok {
					if code >= 0xD800 && code <= 0xDBFF {
						if i+12 <= len(s) && s[i+6] == '\\' && s[i+7] == 'u' {
							if low, ok2 := parseHex4(s[i+8 : i+12]); ok2 && low >= 0xDC00 && low <= 0xDFFF {
								i += 11
								continue
							}
						}
						return true
					}
					if code >= 0xDC00 && code <= 0xDFFF {
						return true
					}
					i += 5
					continue
				}
			}
			i++
		}
	}
	return false
}

//export ruspell_abi_version
func ruspell_abi_version() C.int {
	return C.int(ruspell.ABIVersion)
}

//export ruspell_version
func ruspell_version() *C.char {
	return C.CString(ruspell.Version)
}

//export ruspell_last_error
func ruspell_last_error() *C.char {
	var buf [1024]byte
	n := C.ruspell_copy_tls_err((*C.char)(unsafe.Pointer(&buf[0])), C.size_t(len(buf)))
	return C.CString(string(buf[:int(n)]))
}

//export ruspell_free_str
func ruspell_free_str(ptr unsafe.Pointer) {
	if ptr != nil {
		C.free(ptr)
	}
}

//export ruspell_new
func ruspell_new() C.int64_t {
	setErr(nil)
	return C.int64_t(registerEngine(ruspell.New()))
}

//export ruspell_load
func ruspell_load(modelDir *C.char, dirLen C.size_t) C.int64_t {
	p, st := readPathArg(modelDir, dirLen)
	if st != statusOK {
		return 0
	}
	eng, err := ruspell.Load(p)
	if err != nil {
		setErr(err)
		return 0
	}
	setErr(nil)
	return C.int64_t(registerEngine(eng))
}

//export ruspell_free_engine
func ruspell_free_engine(handle C.int64_t) {
	id := int64(handle)
	if id <= 0 {
		return
	}
	handlesMu.Lock()
	delete(handles, id)
	handlesMu.Unlock()
}

//export ruspell_with_options
func ruspell_with_options(handle C.int64_t, optFlags C.uint64_t) C.int64_t {
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return 0
	}
	opts, err := optionsFromFlags(uint64(optFlags))
	if err != nil {
		setErr(err)
		return 0
	}
	cloned := eng.WithOptions(opts)
	setErr(nil)
	return C.int64_t(registerEngine(cloned))
}

//export ruspell_with_whitelist
func ruspell_with_whitelist(handle C.int64_t, wordsNewline *C.char, wordsLen C.size_t) C.int64_t {
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return 0
	}
	raw, st := readInputBytes(wordsNewline, wordsLen, maxSingleInputBytes)
	if st != statusOK {
		return 0
	}
	if !utf8.Valid(raw) {
		setErr(errors.New("whitelist contains invalid UTF-8"))
		return 0
	}
	var words []string
	if len(raw) > 0 {
		for _, line := range strings.Split(string(raw), "\n") {
			w := strings.TrimSpace(line)
			if w == "" || strings.HasPrefix(w, "#") {
				continue
			}
			words = append(words, w)
		}
	}
	cloned := eng.WithWhitelist(words...)
	setErr(nil)
	return C.int64_t(registerEngine(cloned))
}

//export ruspell_with_whitelist_file
func ruspell_with_whitelist_file(handle C.int64_t, path *C.char, pathLen C.size_t) C.int64_t {
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return 0
	}
	p, st := readPathArg(path, pathLen)
	if st != statusOK {
		return 0
	}
	cloned, err := eng.WithWhitelistFile(p)
	if err != nil {
		setErr(err)
		return 0
	}
	setErr(nil)
	return C.int64_t(registerEngine(cloned))
}

//export ruspell_with_overrides_json
func ruspell_with_overrides_json(handle C.int64_t, jsonBuf *C.char, jsonLen C.size_t) C.int64_t {
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return 0
	}
	raw, st := readInputBytes(jsonBuf, jsonLen, maxSingleInputBytes)
	if st != statusOK {
		return 0
	}
	if !utf8.Valid(raw) {
		setErr(errors.New("overrides JSON contains invalid UTF-8"))
		return 0
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		setErr(nil)
		return C.int64_t(registerEngine(eng.WithOverrides(nil)))
	}
	if hasLoneJSONSurrogate(string(raw)) {
		setErr(errors.New("overrides JSON contains unpaired UTF-16 surrogate escape"))
		return 0
	}
	var pairs map[string]string
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&pairs); err != nil {
		setErr(fmt.Errorf("parse overrides JSON: %w", err))
		return 0
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		setErr(errors.New("overrides JSON contains trailing data"))
		return 0
	}
	cloned := eng.WithOverrides(pairs)
	setErr(nil)
	return C.int64_t(registerEngine(cloned))
}

//export ruspell_with_overrides_file
func ruspell_with_overrides_file(handle C.int64_t, path *C.char, pathLen C.size_t) C.int64_t {
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return 0
	}
	p, st := readPathArg(path, pathLen)
	if st != statusOK {
		return 0
	}
	cloned, err := eng.WithOverridesFile(p)
	if err != nil {
		setErr(err)
		return 0
	}
	setErr(nil)
	return C.int64_t(registerEngine(cloned))
}

//export ruspell_stats_json
func ruspell_stats_json(handle C.int64_t, outJSON **C.char, outLen *C.size_t) C.int {
	clearOut(outJSON, outLen)
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return statusInvalidHandle
	}
	payload := struct {
		Version            string            `json:"version"`
		ABIVersion         int               `json:"abi_version"`
		ModelSchemaVersion int               `json:"model_schema_version"`
		Fingerprint        string            `json:"fingerprint"`
		Stats              ruspell.Stats     `json:"stats"`
		Manifest           *ruspell.Manifest `json:"manifest,omitempty"`
	}{
		Version:            ruspell.Version,
		ABIVersion:         ruspell.ABIVersion,
		ModelSchemaVersion: ruspell.ModelSchemaVersion,
		Fingerprint:        eng.Fingerprint(),
		Stats:              eng.Stats(),
		Manifest:           eng.Manifest(),
	}
	b, err := json.Marshal(payload)
	if err != nil {
		setErr(err)
		return statusInternalErr
	}
	setErr(nil)
	return C.int(allocCBytes(b, outJSON, outLen))
}

//export ruspell_fix
func ruspell_fix(handle C.int64_t, text *C.char, textLen C.size_t, optFlags C.uint64_t, outPtr **C.char, outLen *C.size_t) C.int {
	clearOut(outPtr, outLen)
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return statusInvalidHandle
	}
	opts, err := optionsFromFlags(uint64(optFlags))
	if err != nil {
		setErr(err)
		return statusInvalidArg
	}
	raw, st := readInputBytes(text, textLen, maxSingleInputBytes)
	if st != statusOK {
		return C.int(st)
	}
	if !utf8.Valid(raw) {
		setErr(errors.New("input text is not valid UTF-8"))
		return statusUTF8Err
	}
	fixed := eng.FixWithOptions(string(raw), opts)
	setErr(nil)
	return C.int(allocCString(fixed, outPtr, outLen))
}

//export ruspell_fix_layout
func ruspell_fix_layout(handle C.int64_t, text *C.char, textLen C.size_t, outPtr **C.char, outLen *C.size_t) C.int {
	clearOut(outPtr, outLen)
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return statusInvalidHandle
	}
	raw, st := readInputBytes(text, textLen, maxSingleInputBytes)
	if st != statusOK {
		return C.int(st)
	}
	if !utf8.Valid(raw) {
		setErr(errors.New("input text is not valid UTF-8"))
		return statusUTF8Err
	}
	fixed := eng.FixLayout(string(raw))
	setErr(nil)
	return C.int(allocCString(fixed, outPtr, outLen))
}

//export ruspell_check_json
func ruspell_check_json(handle C.int64_t, text *C.char, textLen C.size_t, optFlags C.uint64_t, outJSON **C.char, outLen *C.size_t) C.int {
	clearOut(outJSON, outLen)
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return statusInvalidHandle
	}
	opts, err := optionsFromFlags(uint64(optFlags))
	if err != nil {
		setErr(err)
		return statusInvalidArg
	}
	raw, st := readInputBytes(text, textLen, maxSingleInputBytes)
	if st != statusOK {
		return C.int(st)
	}
	if !utf8.Valid(raw) {
		setErr(errors.New("input text is not valid UTF-8"))
		return statusUTF8Err
	}
	res := eng.CheckWithOptions(string(raw), opts)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(res); err != nil {
		setErr(err)
		return statusInternalErr
	}
	b := bytes.TrimSuffix(buf.Bytes(), []byte{'\n'})
	setErr(nil)
	return C.int(allocCBytes(b, outJSON, outLen))
}

//export ruspell_in_vocab
func ruspell_in_vocab(handle C.int64_t, word *C.char, wordLen C.size_t) C.int {
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return statusInvalidHandle
	}
	raw, st := readInputBytes(word, wordLen, maxSingleInputBytes)
	if st != statusOK {
		return C.int(st)
	}
	if !utf8.Valid(raw) {
		setErr(errors.New("input word is not valid UTF-8"))
		return statusUTF8Err
	}
	inVocab := eng.InVocab(string(raw))
	setErr(nil)
	if inVocab {
		return 1
	}
	return 0
}

func decodeFramedStrings(raw []byte) ([]string, int) {
	if len(raw) < 4 {
		setErr(errors.New("framed batch buffer too short (missing uint32 item count)"))
		return nil, statusInvalidArg
	}
	cntU := uint64(binary.LittleEndian.Uint32(raw[:4]))
	if cntU > uint64(maxBatchItems) {
		setErr(fmt.Errorf("framed batch item count %d exceeds limit %d", cntU, maxBatchItems))
		return nil, statusInvalidArg
	}
	if cntU > uint64(len(raw)-4)/4 {
		setErr(fmt.Errorf("framed batch truncated: declared %d items cannot fit in %d bytes", cntU, len(raw)))
		return nil, statusInvalidArg
	}
	cnt := int(cntU)
	items := make([]string, cnt)
	pos := 4
	for i := 0; i < cnt; i++ {
		if pos+4 > len(raw) {
			setErr(fmt.Errorf("framed batch truncated at item %d length header", i))
			return nil, statusInvalidArg
		}
		nU := uint64(binary.LittleEndian.Uint32(raw[pos : pos+4]))
		pos += 4
		if nU > uint64(maxSingleInputBytes) {
			setErr(fmt.Errorf("framed batch item %d length %d exceeds single-item limit %d", i, nU, maxSingleInputBytes))
			return nil, statusInvalidArg
		}
		n := int(nU)
		if n > len(raw)-pos {
			setErr(fmt.Errorf("framed batch truncated at item %d payload (need %d, have %d)", i, n, len(raw)-pos))
			return nil, statusInvalidArg
		}
		slice := raw[pos : pos+n]
		if !utf8.Valid(slice) {
			setErr(fmt.Errorf("framed batch item %d contains invalid UTF-8", i))
			return nil, statusUTF8Err
		}
		items[i] = string(slice)
		pos += n
	}
	if pos != len(raw) {
		setErr(fmt.Errorf("framed batch has %d unexpected trailing bytes", len(raw)-pos))
		return nil, statusInvalidArg
	}
	return items, statusOK
}

func encodeFramedStrings(items []string) ([]byte, error) {
	total := 4
	for _, s := range items {
		if len(s) > maxSingleInputBytes {
			return nil, fmt.Errorf("batch output item length %d exceeds limit", len(s))
		}
		total += 4 + len(s)
	}
	if total > maxBatchInputBytes {
		return nil, fmt.Errorf("framed batch output size %d exceeds limit %d", total, maxBatchInputBytes)
	}
	buf := make([]byte, total)
	binary.LittleEndian.PutUint32(buf[:4], uint32(len(items)))
	pos := 4
	for _, s := range items {
		binary.LittleEndian.PutUint32(buf[pos:pos+4], uint32(len(s)))
		pos += 4
		copy(buf[pos:pos+len(s)], s)
		pos += len(s)
	}
	return buf, nil
}

//export ruspell_fix_batch_framed
func ruspell_fix_batch_framed(
	handle C.int64_t,
	framedIn *C.char,
	inLen C.size_t,
	optFlags C.uint64_t,
	workers C.int,
	outPtr **C.char,
	outLen *C.size_t,
) C.int {
	clearOut(outPtr, outLen)
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return statusInvalidHandle
	}
	opts, err := optionsFromFlags(uint64(optFlags))
	if err != nil {
		setErr(err)
		return statusInvalidArg
	}
	if int(workers) > maxWorkersCap {
		setErr(fmt.Errorf("workers must be <= %d, got %d", maxWorkersCap, int(workers)))
		return statusInvalidArg
	}
	raw, st := readInputBytes(framedIn, inLen, maxBatchInputBytes)
	if st != statusOK {
		return C.int(st)
	}
	items, st := decodeFramedStrings(raw)
	if st != statusOK {
		return C.int(st)
	}
	fixed := eng.FixBatchWithOptions(items, opts, int(workers))
	encoded, err := encodeFramedStrings(fixed)
	if err != nil {
		setErr(err)
		return statusInternalErr
	}
	setErr(nil)
	return C.int(allocCBytes(encoded, outPtr, outLen))
}

//export ruspell_fix_layout_batch_framed
func ruspell_fix_layout_batch_framed(
	handle C.int64_t,
	framedIn *C.char,
	inLen C.size_t,
	workers C.int,
	outPtr **C.char,
	outLen *C.size_t,
) C.int {
	clearOut(outPtr, outLen)
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return statusInvalidHandle
	}
	if int(workers) > maxWorkersCap {
		setErr(fmt.Errorf("workers must be <= %d, got %d", maxWorkersCap, int(workers)))
		return statusInvalidArg
	}
	raw, st := readInputBytes(framedIn, inLen, maxBatchInputBytes)
	if st != statusOK {
		return C.int(st)
	}
	items, st := decodeFramedStrings(raw)
	if st != statusOK {
		return C.int(st)
	}
	fixed := eng.FixLayoutBatch(items, int(workers))
	encoded, err := encodeFramedStrings(fixed)
	if err != nil {
		setErr(err)
		return statusInternalErr
	}
	setErr(nil)
	return C.int(allocCBytes(encoded, outPtr, outLen))
}

func readTSVLineLimited(br *bufio.Reader, maxBytes int) (string, bool, error) {
	hardRawCap := maxBytes + 2
	var buf []byte
	hadLF := false
	for {
		frag, err := br.ReadSlice('\n')
		if len(frag) > hardRawCap-len(buf) {
			return "", false, fmt.Errorf("TSV line exceeds %d bytes", maxBytes)
		}
		buf = append(buf, frag...)
		if err == nil {
			hadLF = true
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(buf) == 0 {
				return "", false, io.EOF
			}
			break
		}
		return "", false, err
	}
	if hadLF {
		buf = bytes.TrimSuffix(buf, []byte{'\n'})
		buf = bytes.TrimSuffix(buf, []byte{'\r'})
	}
	if len(buf) > maxBytes {
		return "", false, fmt.Errorf("TSV line exceeds %d bytes", maxBytes)
	}
	if !utf8.Valid(buf) {
		return "", false, errors.New("TSV input contains invalid UTF-8")
	}
	return string(buf), true, nil
}

func processTSVRow(eng *ruspell.Engine, opts ruspell.Options, line string, col int, keepOrig bool) (string, bool) {
	fields := strings.Split(line, "\t")
	if col < 0 || col >= len(fields) {
		if keepOrig {
			return line + "\t", false
		}
		return line, false
	}
	orig := fields[col]
	fixed := eng.FixWithOptions(orig, opts)
	changed := fixed != orig
	if keepOrig {
		return line + "\t" + fixed, changed
	}
	fields[col] = fixed
	return strings.Join(fields, "\t"), changed
}

// inspectRegularOutTarget inspects an existing outP and rejects directories,
// special files (FIFO, socket, device, dangling/special symlink targets), and
// in-place overwrites of inInfo. Returns (exists, fileInfo, statusCode, err).
func inspectRegularOutTarget(outP string, inInfo os.FileInfo) (bool, os.FileInfo, int, error) {
	linfo, lerr := os.Lstat(outP)
	if lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return false, nil, statusOK, nil
		}
		return false, nil, statusIOErr, lerr
	}
	info := linfo
	if linfo.Mode()&os.ModeSymlink != 0 {
		sinfo, serr := os.Stat(outP)
		if serr != nil {
			if errors.Is(serr, os.ErrNotExist) {
				return false, nil, statusInvalidArg, fmt.Errorf("output path %q is a dangling symlink", outP)
			}
			return false, nil, statusIOErr, serr
		}
		info = sinfo
	}
	if info.IsDir() {
		return false, nil, statusInvalidArg, fmt.Errorf("output path %q is a directory", outP)
	}
	if !info.Mode().IsRegular() {
		return false, nil, statusInvalidArg, fmt.Errorf("output path %q is not a regular file", outP)
	}
	if os.SameFile(inInfo, info) {
		return false, nil, statusInvalidArg, fmt.Errorf("refusing to overwrite input file in place: %q", outP)
	}
	return true, info, statusOK, nil
}

// resolveUmaskFilePerm computes the default permission bits for a newly created file
// (0666 &^ umask) thread-safely without mutating process-global umask.
func resolveUmaskFilePerm(dir string) (os.FileMode, error) {
	pid := os.Getpid()
	for attempt := 0; attempt < 32; attempt++ {
		seq := atomic.AddUint64(&probeSeq, 1)
		p := filepath.Join(dir, fmt.Sprintf(".ruspell-perm-%d-%d.tmp", pid, seq))
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return 0, err
		}
		st, serr := f.Stat()
		_ = f.Close()
		_ = os.Remove(p)
		if serr != nil {
			return 0, serr
		}
		return st.Mode().Perm(), nil
	}
	return 0, errors.New("could not determine default file permissions in output directory")
}

//export ruspell_fix_tsv_file
func ruspell_fix_tsv_file(
	handle C.int64_t,
	inPath *C.char,
	inLen C.size_t,
	outPath *C.char,
	outLen C.size_t,
	col C.int,
	optFlags C.uint64_t,
	workers C.int,
	keepOrig C.int,
	outRows *C.int64_t,
	outChanged *C.int64_t,
) C.int {
	if outRows != nil {
		*outRows = 0
	}
	if outChanged != nil {
		*outChanged = 0
	}
	eng := lookupEngine(int64(handle))
	if eng == nil {
		setErr(errors.New("invalid ruspell handle"))
		return statusInvalidHandle
	}
	opts, err := optionsFromFlags(uint64(optFlags))
	if err != nil {
		setErr(err)
		return statusInvalidArg
	}
	if int(col) < 0 {
		setErr(fmt.Errorf("col must be >= 0, got %d", int(col)))
		return statusInvalidArg
	}
	if int(workers) > maxWorkersCap {
		setErr(fmt.Errorf("workers must be <= %d, got %d", maxWorkersCap, int(workers)))
		return statusInvalidArg
	}
	inP, st := readPathArg(inPath, inLen)
	if st != statusOK {
		return C.int(st)
	}
	outP, st := readPathArg(outPath, outLen)
	if st != statusOK {
		return C.int(st)
	}

	inFile, err := os.Open(inP)
	if err != nil {
		setErr(err)
		return statusIOErr
	}
	defer inFile.Close()
	inInfo, err := inFile.Stat()
	if err != nil {
		setErr(err)
		return statusIOErr
	}
	if inInfo.IsDir() {
		setErr(fmt.Errorf("input path %q is a directory", inP))
		return statusInvalidArg
	}
	hadExistingOut, initOutInfo, targetSt, targetErr := inspectRegularOutTarget(outP, inInfo)
	if targetErr != nil {
		setErr(targetErr)
		return C.int(targetSt)
	}

	outDir := filepath.Dir(outP)
	// Keep temporary file strictly private (0600 from CreateTemp) throughout all writes.
	outFile, err := os.CreateTemp(outDir, ".ruspell-tsv-*.tmp")
	if err != nil {
		setErr(err)
		return statusIOErr
	}
	tmpPath := outFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = outFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	commitTemp := func() int {
		// Re-inspect destination BEFORE widening permissions on the private (0600) temp file.
		// Abort safely if destination appeared, disappeared, was replaced, or had its mode changed
		// concurrently (e.g. owner tightened 0644 -> 0600 while fix_tsv was running).
		curExists, curInfo, vst, verr := inspectRegularOutTarget(outP, inInfo)
		if verr != nil {
			setErr(verr)
			return vst
		}
		var targetPerm os.FileMode
		if hadExistingOut {
			if !curExists || !os.SameFile(initOutInfo, curInfo) {
				setErr(fmt.Errorf("output file %q was replaced or removed concurrently during processing", outP))
				return statusIOErr
			}
			if curInfo.Mode().Perm() != initOutInfo.Mode().Perm() {
				setErr(fmt.Errorf("output file %q permissions changed concurrently during processing (%04o -> %04o)",
					outP, initOutInfo.Mode().Perm(), curInfo.Mode().Perm()))
				return statusIOErr
			}
			targetPerm = curInfo.Mode().Perm()
		} else {
			if curExists {
				setErr(fmt.Errorf("output file %q appeared concurrently during processing", outP))
				return statusIOErr
			}
			p, perr := resolveUmaskFilePerm(outDir)
			if perr != nil {
				setErr(perr)
				return statusIOErr
			}
			targetPerm = p
		}
		if cerr := outFile.Chmod(targetPerm); cerr != nil {
			setErr(cerr)
			return statusIOErr
		}
		if cerr := outFile.Close(); cerr != nil {
			setErr(cerr)
			return statusIOErr
		}
		if rerr := os.Rename(tmpPath, outP); rerr != nil {
			setErr(rerr)
			return statusIOErr
		}
		committed = true
		return statusOK
	}

	wCount := int(workers)
	if wCount <= 0 {
		wCount = runtime.GOMAXPROCS(0)
		if wCount < 1 {
			wCount = 1
		}
		if wCount > 8 {
			wCount = 8
		}
	}

	keep := keepOrig != 0
	colIdx := int(col)
	var rowsCount int64
	var changedCount int64

	if wCount == 1 {
		br := bufio.NewReaderSize(inFile, 64*1024)
		bw := bufio.NewWriterSize(outFile, 64*1024)
		for {
			line, ok, rerr := readTSVLineLimited(br, maxTSVLineBytes)
			if errors.Is(rerr, io.EOF) {
				break
			}
			if rerr != nil {
				setErr(rerr)
				if strings.Contains(rerr.Error(), "UTF-8") {
					return statusUTF8Err
				}
				return statusIOErr
			}
			if !ok {
				break
			}
			outLine, ch := processTSVRow(eng, opts, line, colIdx, keep)
			rowsCount++
			if ch {
				changedCount++
			}
			if _, werr := bw.WriteString(outLine); werr != nil {
				setErr(werr)
				return statusIOErr
			}
			if werr := bw.WriteByte('\n'); werr != nil {
				setErr(werr)
				return statusIOErr
			}
		}
		if ferr := bw.Flush(); ferr != nil {
			setErr(ferr)
			return statusIOErr
		}
		if cst := commitTemp(); cst != statusOK {
			return C.int(cst)
		}
		if outRows != nil {
			*outRows = C.int64_t(rowsCount)
		}
		if outChanged != nil {
			*outChanged = C.int64_t(changedCount)
		}
		setErr(nil)
		return statusOK
	}

	type tsvJob struct {
		seq  uint64
		line string
	}
	type tsvRes struct {
		seq     uint64
		line    string
		changed bool
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	queueCap := wCount * 8
	if queueCap > 512 {
		queueCap = 512
	}
	windowSem := make(chan struct{}, queueCap)
	jobs := make(chan tsvJob, queueCap)
	results := make(chan tsvRes, queueCap)

	var readErrMu sync.Mutex
	var readErr error
	setReadErr := func(e error) {
		readErrMu.Lock()
		if readErr == nil {
			readErr = e
		}
		readErrMu.Unlock()
	}

	var readerWG sync.WaitGroup
	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		defer close(jobs)
		br := bufio.NewReaderSize(inFile, 64*1024)
		var seq uint64
		for {
			select {
			case <-ctx.Done():
				return
			case windowSem <- struct{}{}:
			}
			line, ok, rerr := readTSVLineLimited(br, maxTSVLineBytes)
			if errors.Is(rerr, io.EOF) || (!ok && rerr == nil) {
				<-windowSem
				return
			}
			if rerr != nil {
				<-windowSem
				setReadErr(rerr)
				cancel()
				return
			}
			select {
			case jobs <- tsvJob{seq: seq, line: line}:
				seq++
			case <-ctx.Done():
				<-windowSem
				return
			}
		}
	}()

	var workersWG sync.WaitGroup
	workersWG.Add(wCount)
	for i := 0; i < wCount; i++ {
		go func() {
			defer workersWG.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job, ok := <-jobs:
					if !ok {
						return
					}
					outLine, ch := processTSVRow(eng, opts, job.line, colIdx, keep)
					select {
					case results <- tsvRes{seq: job.seq, line: outLine, changed: ch}:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}

	go func() {
		workersWG.Wait()
		close(results)
	}()

	bw := bufio.NewWriterSize(outFile, 64*1024)
	pending := make(map[uint64]tsvRes, queueCap)
	var nextSeq uint64
	var writeErr error

	for res := range results {
		if writeErr != nil {
			continue
		}
		pending[res.seq] = res
		for {
			r, ready := pending[nextSeq]
			if !ready {
				break
			}
			delete(pending, nextSeq)
			nextSeq++
			<-windowSem
			rowsCount++
			if r.changed {
				changedCount++
			}
			if _, werr := bw.WriteString(r.line); werr != nil {
				writeErr = werr
				cancel()
				break
			}
			if werr := bw.WriteByte('\n'); werr != nil {
				writeErr = werr
				cancel()
				break
			}
		}
	}

	workersWG.Wait()
	if writeErr != nil {
		_ = inFile.Close()
		readerWG.Wait()
		setErr(writeErr)
		return statusIOErr
	}
	readerWG.Wait()
	readErrMu.Lock()
	rErr := readErr
	readErrMu.Unlock()
	if rErr != nil {
		setErr(rErr)
		if strings.Contains(rErr.Error(), "UTF-8") {
			return statusUTF8Err
		}
		return statusIOErr
	}
	if ferr := bw.Flush(); ferr != nil {
		setErr(ferr)
		return statusIOErr
	}
	if cst := commitTemp(); cst != statusOK {
		return C.int(cst)
	}
	if outRows != nil {
		*outRows = C.int64_t(rowsCount)
	}
	if outChanged != nil {
		*outChanged = C.int64_t(changedCount)
	}
	setErr(nil)
	return statusOK
}

func main() {}
