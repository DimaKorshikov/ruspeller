"""Low-level ctypes binding to the Go C-shared library (`libruspell.so` / `.dylib` / `ruspell.dll`)."""
from __future__ import annotations

import ctypes
import json
import os
import platform
import struct
from pathlib import Path
from typing import Any, Sequence

EXPECTED_ABI_VERSION = 1

# Input size caps matching capi/capi.go (checked before allocating large buffers)
MAX_SINGLE_INPUT_BYTES = 64 * 1024 * 1024
MAX_BATCH_INPUT_BYTES = 256 * 1024 * 1024
MAX_BATCH_ITEMS = 2_000_000
MAX_C_INT = (1 << 31) - 1

# C-ABI status codes matching capi/libruspell.h
RUSPELL_OK = 0
RUSPELL_ERR_INVALID_HANDLE = -1
RUSPELL_ERR_INVALID_ARG = -2
RUSPELL_ERR_LOAD = -3
RUSPELL_ERR_UTF8 = -4
RUSPELL_ERR_IO = -5
RUSPELL_ERR_INTERNAL = -6

# Option bitmask flags matching capi/libruspell.h
OPT_PROFILE_BALANCED = 1 << 0
OPT_DISABLE_LAYOUT = 1 << 1
OPT_DISABLE_RU_TO_EN_LAYOUT = 1 << 2
OPT_DISABLE_TYPOS = 1 << 3
OPT_DISABLE_BIGRAMS = 1 << 4
OPT_DISABLE_REAL_WORD_CONTEXT = 1 << 5
OPT_DISABLE_SEGMENTATION = 1 << 6
OPT_DISABLE_SPLIT = 1 << 7
OPT_DISABLE_MERGE = 1 << 8
OPT_BY_WORDS = 1 << 9
OPT_CHECK_DIGITS = 1 << 10
OPT_CHECK_URLS = 1 << 11
OPT_CHECK_ROMAN_NUMERALS = 1 << 12
OPT_IGNORE_UPPERCASE = 1 << 13
OPT_IGNORE_LATIN = 1 << 14
OPT_FIND_REPEAT_WORDS = 1 << 15

# Track the PID that first loaded the Go CGO shared library.
# Go's runtime starts background OS threads on library initialization; calling into CGO
# inside a child process created via os.fork() after load can deadlock. Tracking _LOADED_PID
# fails fast with a clear RuntimeError and prevents __del__/close() from deadlocking on exit.
_LOADED_PID: int | None = None
_LIB_CACHE: dict[Path, "NativeLib"] = {}


class RuSpellError(RuntimeError):
    """Base error raised by ruspell native/Python operations."""


class RuSpellVersionError(RuSpellError):
    """Raised when library version, C-ABI, or model manifest constraints are violated."""


def check_fork_safety(*, allow_skip: bool = False) -> bool:
    """Verify current PID matches the PID that loaded libruspell (guards against os.fork() after load).

    Returns True when safe to enter CGO. In a forked child after parent load:
    - if allow_skip=True (used in close()/__del__), returns False without entering Go;
    - otherwise raises RuntimeError advising multiprocessing 'spawn' or loading after fork.
    """
    if _LOADED_PID is not None and os.getpid() != _LOADED_PID:
        if allow_skip:
            return False
        raise RuntimeError(
            f"ruspell native library was loaded in parent PID {_LOADED_PID} before os.fork() "
            f"(current PID {os.getpid()}). Calling Go CGO after fork() can deadlock; "
            "use multiprocessing.get_context('spawn') or initialize RuSpell() only after fork()."
        )
    return True


def _lib_filenames() -> tuple[str, ...]:
    s = platform.system()
    if s == "Darwin":
        return ("libruspell.dylib",)
    if s == "Windows":
        return ("ruspell.dll", "libruspell.dll")
    return ("libruspell.so",)


def find_shared_library(explicit: str | Path | None = None) -> Path | None:
    """Locate the compiled libruspell shared library."""
    if explicit is not None:
        p = Path(explicit)
        return p if p.is_file() else None
    env_lib = os.environ.get("RUSPELL_LIB_PATH")
    if env_lib:
        p = Path(env_lib)
        if p.is_file():
            return p
    pkg_dir = Path(__file__).resolve().parent
    search_dirs = [pkg_dir]
    if len(pkg_dir.parents) >= 2:
        repo_root = pkg_dir.parents[1]
        search_dirs.extend([repo_root / "bin", repo_root])
    for d in search_dirs:
        for fname in _lib_filenames():
            cand = d / fname
            if cand.is_file():
                return cand
    return None


def find_model_dir(explicit: str | Path | None = None) -> Path | None:
    """Locate the ruspell model directory containing manifest.json."""
    if explicit is not None:
        p = Path(explicit)
        return p if p.is_dir() else None
    env_dir = os.environ.get("RUSPELL_MODEL_DIR")
    if env_dir:
        p = Path(env_dir)
        if (p / "manifest.json").is_file():
            return p
    pkg_dir = Path(__file__).resolve().parent
    cands = [pkg_dir / "model"]
    if len(pkg_dir.parents) >= 2:
        cands.append(pkg_dir.parents[1] / "model")
    for cand in cands:
        if (cand / "manifest.json").is_file():
            return cand
    return None


_UTF8_ENCODE_CHUNK_CHARS = 1_048_576


def _encode_utf8_bounded(text: str, max_bytes: int, idx: int) -> bytes:
    """Encode text to UTF-8 without allocating a full oversized bytes copy."""
    if len(text) > max_bytes:
        raise ValueError(
            f"framed batch item {idx} exceeds byte budget {max_bytes} (len={len(text)} chars)"
        )
    if len(text) * 4 <= max_bytes:
        return text.encode("utf-8")
    parts: list[bytes] = []
    acc = 0
    for off in range(0, len(text), _UTF8_ENCODE_CHUNK_CHARS):
        chunk_b = text[off : off + _UTF8_ENCODE_CHUNK_CHARS].encode("utf-8")
        acc += len(chunk_b)
        if acc > max_bytes:
            raise ValueError(
                f"framed batch item {idx} UTF-8 length exceeds byte budget {max_bytes}"
            )
        parts.append(chunk_b)
    return b"".join(parts)


def encode_framed_batch(texts: Sequence[str]) -> bytes:
    """Encode strings into length-prefixed little-endian binary framing (lossless for \\n and \\x00)."""
    cnt = len(texts)
    if cnt > MAX_BATCH_ITEMS:
        raise ValueError(f"framed batch item count {cnt} exceeds limit {MAX_BATCH_ITEMS}")
    if 4 + cnt * 4 > MAX_BATCH_INPUT_BYTES:
        raise ValueError(
            f"framed batch header size {4 + cnt * 4} exceeds limit {MAX_BATCH_INPUT_BYTES}"
        )
    encoded: list[bytes] = []
    total = 4
    for idx, t in enumerate(texts):
        rem_headers = (cnt - idx - 1) * 4
        remaining_for_item = MAX_BATCH_INPUT_BYTES - total - 4 - rem_headers
        if remaining_for_item < 0:
            raise ValueError(f"framed batch total size exceeds limit {MAX_BATCH_INPUT_BYTES}")
        item_cap = min(MAX_SINGLE_INPUT_BYTES, remaining_for_item)
        b = _encode_utf8_bounded(t, item_cap, idx)
        total += 4 + len(b)
        encoded.append(b)
    buf = bytearray(total)
    struct.pack_into("<I", buf, 0, len(encoded))
    pos = 4
    for b in encoded:
        n = len(b)
        struct.pack_into("<I", buf, pos, n)
        pos += 4
        if n:
            buf[pos : pos + n] = b
            pos += n
    return bytes(buf)


def decode_framed_batch(raw: bytes) -> list[str]:
    """Decode length-prefixed little-endian binary framing returned by ruspell_*_batch_framed."""
    if len(raw) < 4:
        raise RuSpellError("malformed framed batch response (truncated header)")
    (count,) = struct.unpack_from("<I", raw, 0)
    out: list[str] = []
    pos = 4
    mv = memoryview(raw)
    total = len(raw)
    for _ in range(count):
        if pos + 4 > total:
            raise RuSpellError("malformed framed batch response (truncated item length)")
        (n,) = struct.unpack_from("<I", raw, pos)
        pos += 4
        if pos + n > total:
            raise RuSpellError("malformed framed batch response (truncated item payload)")
        out.append(bytes(mv[pos : pos + n]).decode("utf-8"))
        pos += n
    if pos != total:
        raise RuSpellError("malformed framed batch response (unexpected trailing bytes)")
    return out


class NativeLib:
    """Thin ctypes facade with ABI verification, fork safety, and ruspell_free_str cleanup."""

    def __init__(self, lib_path: Path) -> None:
        global _LOADED_PID
        check_fork_safety()
        self.path = lib_path.resolve()
        dll_dir_handle = None
        if platform.system() == "Windows" and hasattr(os, "add_dll_directory"):
            try:
                dll_dir_handle = os.add_dll_directory(str(self.path.parent))
            except OSError:
                dll_dir_handle = None
        try:
            lib = ctypes.CDLL(str(self.path))
        finally:
            if dll_dir_handle is not None:
                dll_dir_handle.close()
        if _LOADED_PID is None:
            _LOADED_PID = os.getpid()
        self._lib = lib

        # Always declare restype=c_void_p for heap-allocated pointers and free strictly via ruspell_free_str
        # (ensures Windows win_amd64 CRT heap compatibility without calling a mismatched libc.free).
        lib.ruspell_free_str.argtypes = [ctypes.c_void_p]
        lib.ruspell_free_str.restype = None

        lib.ruspell_abi_version.argtypes = []
        lib.ruspell_abi_version.restype = ctypes.c_int

        lib.ruspell_version.argtypes = []
        lib.ruspell_version.restype = ctypes.c_void_p

        lib.ruspell_last_error.argtypes = []
        lib.ruspell_last_error.restype = ctypes.c_void_p

        # Verify ABI BEFORE binding or invoking any engine operations
        self.abi_version: int = int(lib.ruspell_abi_version())
        if self.abi_version != EXPECTED_ABI_VERSION:
            raise RuSpellVersionError(
                f"Incompatible libruspell ABI version {self.abi_version} "
                f"(expected {EXPECTED_ABI_VERSION}). Rebuild with: make build-lib"
            )
        self.version: str = self._take_cstr(lib.ruspell_version())

        lib.ruspell_new.argtypes = []
        lib.ruspell_new.restype = ctypes.c_int64

        lib.ruspell_load.argtypes = [ctypes.c_char_p, ctypes.c_size_t]
        lib.ruspell_load.restype = ctypes.c_int64

        lib.ruspell_free_engine.argtypes = [ctypes.c_int64]
        lib.ruspell_free_engine.restype = None

        lib.ruspell_with_options.argtypes = [ctypes.c_int64, ctypes.c_uint64]
        lib.ruspell_with_options.restype = ctypes.c_int64

        lib.ruspell_with_whitelist.argtypes = [ctypes.c_int64, ctypes.c_char_p, ctypes.c_size_t]
        lib.ruspell_with_whitelist.restype = ctypes.c_int64

        lib.ruspell_with_whitelist_file.argtypes = [ctypes.c_int64, ctypes.c_char_p, ctypes.c_size_t]
        lib.ruspell_with_whitelist_file.restype = ctypes.c_int64

        lib.ruspell_with_overrides_json.argtypes = [ctypes.c_int64, ctypes.c_char_p, ctypes.c_size_t]
        lib.ruspell_with_overrides_json.restype = ctypes.c_int64

        lib.ruspell_with_overrides_file.argtypes = [ctypes.c_int64, ctypes.c_char_p, ctypes.c_size_t]
        lib.ruspell_with_overrides_file.restype = ctypes.c_int64

        lib.ruspell_stats_json.argtypes = [
            ctypes.c_int64,
            ctypes.POINTER(ctypes.c_void_p),
            ctypes.POINTER(ctypes.c_size_t),
        ]
        lib.ruspell_stats_json.restype = ctypes.c_int

        in_vocab_fn = getattr(lib, "ruspell_in_vocab", None)
        if in_vocab_fn is not None:
            in_vocab_fn.argtypes = [ctypes.c_int64, ctypes.c_char_p, ctypes.c_size_t]
            in_vocab_fn.restype = ctypes.c_int
        self._has_in_vocab = in_vocab_fn is not None

        lib.ruspell_fix.argtypes = [
            ctypes.c_int64,
            ctypes.c_char_p,
            ctypes.c_size_t,
            ctypes.c_uint64,
            ctypes.POINTER(ctypes.c_void_p),
            ctypes.POINTER(ctypes.c_size_t),
        ]
        lib.ruspell_fix.restype = ctypes.c_int

        lib.ruspell_fix_layout.argtypes = [
            ctypes.c_int64,
            ctypes.c_char_p,
            ctypes.c_size_t,
            ctypes.POINTER(ctypes.c_void_p),
            ctypes.POINTER(ctypes.c_size_t),
        ]
        lib.ruspell_fix_layout.restype = ctypes.c_int

        lib.ruspell_check_json.argtypes = [
            ctypes.c_int64,
            ctypes.c_char_p,
            ctypes.c_size_t,
            ctypes.c_uint64,
            ctypes.POINTER(ctypes.c_void_p),
            ctypes.POINTER(ctypes.c_size_t),
        ]
        lib.ruspell_check_json.restype = ctypes.c_int

        lib.ruspell_fix_batch_framed.argtypes = [
            ctypes.c_int64,
            ctypes.c_char_p,
            ctypes.c_size_t,
            ctypes.c_uint64,
            ctypes.c_int,
            ctypes.POINTER(ctypes.c_void_p),
            ctypes.POINTER(ctypes.c_size_t),
        ]
        lib.ruspell_fix_batch_framed.restype = ctypes.c_int

        lib.ruspell_fix_layout_batch_framed.argtypes = [
            ctypes.c_int64,
            ctypes.c_char_p,
            ctypes.c_size_t,
            ctypes.c_int,
            ctypes.POINTER(ctypes.c_void_p),
            ctypes.POINTER(ctypes.c_size_t),
        ]
        lib.ruspell_fix_layout_batch_framed.restype = ctypes.c_int

        lib.ruspell_fix_tsv_file.argtypes = [
            ctypes.c_int64,
            ctypes.c_char_p,
            ctypes.c_size_t,
            ctypes.c_char_p,
            ctypes.c_size_t,
            ctypes.c_int,
            ctypes.c_uint64,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.POINTER(ctypes.c_int64),
            ctypes.POINTER(ctypes.c_int64),
        ]
        lib.ruspell_fix_tsv_file.restype = ctypes.c_int

    def _take_cstr(self, ptr: int | None) -> str:
        if not ptr:
            return ""
        try:
            raw = ctypes.string_at(ptr)
            return raw.decode("utf-8", errors="replace")
        finally:
            self._lib.ruspell_free_str(ptr)

    def _take_bytes(self, ptr: ctypes.c_void_p, length: ctypes.c_size_t) -> bytes:
        addr = ptr.value
        if not addr:
            return b""
        try:
            return ctypes.string_at(addr, int(length.value))
        finally:
            self._lib.ruspell_free_str(addr)

    def last_error(self) -> str:
        check_fork_safety()
        return self._take_cstr(self._lib.ruspell_last_error())

    def _raise_status(self, code: int, op: str) -> None:
        detail = self.last_error() or f"status={code}"
        if code == RUSPELL_ERR_UTF8:
            raise ValueError(f"ruspell {op}: {detail}")
        if code == RUSPELL_ERR_INVALID_ARG:
            raise ValueError(f"ruspell {op}: {detail}")
        if code == RUSPELL_ERR_IO:
            raise OSError(f"ruspell {op}: {detail}")
        raise RuSpellError(f"ruspell {op}: {detail}")

    def new_engine(self) -> int:
        check_fork_safety()
        h = int(self._lib.ruspell_new())
        if h <= 0:
            raise RuSpellError(f"ruspell_new failed: {self.last_error()}")
        return h

    def load_engine(self, model_dir: str) -> int:
        check_fork_safety()
        b = model_dir.encode("utf-8")
        h = int(self._lib.ruspell_load(b, len(b)))
        if h <= 0:
            raise RuSpellError(f"ruspell_load({model_dir!r}) failed: {self.last_error()}")
        return h

    def free_engine(self, handle: int) -> None:
        if handle <= 0:
            return
        if not check_fork_safety(allow_skip=True):
            return
        self._lib.ruspell_free_engine(handle)

    def with_options(self, handle: int, opt_flags: int) -> int:
        check_fork_safety()
        h = int(self._lib.ruspell_with_options(handle, opt_flags))
        if h <= 0:
            raise RuSpellError(f"ruspell_with_options failed: {self.last_error()}")
        return h

    def with_whitelist(self, handle: int, words_newline: str) -> int:
        check_fork_safety()
        b = words_newline.encode("utf-8")
        h = int(self._lib.ruspell_with_whitelist(handle, b, len(b)))
        if h <= 0:
            raise RuSpellError(f"ruspell_with_whitelist failed: {self.last_error()}")
        return h

    def with_whitelist_file(self, handle: int, path: str) -> int:
        check_fork_safety()
        b = path.encode("utf-8")
        h = int(self._lib.ruspell_with_whitelist_file(handle, b, len(b)))
        if h <= 0:
            raise RuSpellError(f"ruspell_with_whitelist_file({path!r}) failed: {self.last_error()}")
        return h

    def with_overrides_json(self, handle: int, payload_json: str) -> int:
        check_fork_safety()
        b = payload_json.encode("utf-8")
        h = int(self._lib.ruspell_with_overrides_json(handle, b, len(b)))
        if h <= 0:
            raise RuSpellError(f"ruspell_with_overrides_json failed: {self.last_error()}")
        return h

    def with_overrides_file(self, handle: int, path: str) -> int:
        check_fork_safety()
        b = path.encode("utf-8")
        h = int(self._lib.ruspell_with_overrides_file(handle, b, len(b)))
        if h <= 0:
            raise RuSpellError(f"ruspell_with_overrides_file({path!r}) failed: {self.last_error()}")
        return h

    def stats_json(self, handle: int) -> dict[str, Any]:
        check_fork_safety()
        out_p = ctypes.c_void_p()
        out_n = ctypes.c_size_t()
        rc = int(self._lib.ruspell_stats_json(handle, ctypes.byref(out_p), ctypes.byref(out_n)))
        if rc != RUSPELL_OK:
            self._raise_status(rc, "stats")
        return json.loads(self._take_bytes(out_p, out_n).decode("utf-8"))

    def in_vocab(self, handle: int, word: str) -> bool:
        check_fork_safety()
        if not self._has_in_vocab:
            raise RuSpellVersionError(
                f"libruspell {self.version} does not export ruspell_in_vocab (requires >= 0.4.3). "
                "Rebuild with: make build-lib"
            )
        b = word.encode("utf-8")
        rc = int(self._lib.ruspell_in_vocab(handle, b, len(b)))
        if rc < 0:
            self._raise_status(rc, "in_vocab")
        return rc == 1

    def fix(self, handle: int, text: str, opt_flags: int = 0) -> str:
        check_fork_safety()
        b = text.encode("utf-8")
        out_p = ctypes.c_void_p()
        out_n = ctypes.c_size_t()
        rc = int(
            self._lib.ruspell_fix(
                handle, b, len(b), opt_flags, ctypes.byref(out_p), ctypes.byref(out_n)
            )
        )
        if rc != RUSPELL_OK:
            self._raise_status(rc, "fix")
        return self._take_bytes(out_p, out_n).decode("utf-8")

    def fix_layout(self, handle: int, text: str) -> str:
        check_fork_safety()
        b = text.encode("utf-8")
        out_p = ctypes.c_void_p()
        out_n = ctypes.c_size_t()
        rc = int(
            self._lib.ruspell_fix_layout(
                handle, b, len(b), ctypes.byref(out_p), ctypes.byref(out_n)
            )
        )
        if rc != RUSPELL_OK:
            self._raise_status(rc, "fix_layout")
        return self._take_bytes(out_p, out_n).decode("utf-8")

    def check_json(self, handle: int, text: str, opt_flags: int = 0) -> dict[str, Any]:
        check_fork_safety()
        b = text.encode("utf-8")
        out_p = ctypes.c_void_p()
        out_n = ctypes.c_size_t()
        rc = int(
            self._lib.ruspell_check_json(
                handle, b, len(b), opt_flags, ctypes.byref(out_p), ctypes.byref(out_n)
            )
        )
        if rc != RUSPELL_OK:
            self._raise_status(rc, "check")
        return json.loads(self._take_bytes(out_p, out_n).decode("utf-8"))

    def fix_batch(
        self, handle: int, texts: Sequence[str], opt_flags: int = 0, workers: int = 0
    ) -> list[str]:
        check_fork_safety()
        framed = encode_framed_batch(texts)
        out_p = ctypes.c_void_p()
        out_n = ctypes.c_size_t()
        rc = int(
            self._lib.ruspell_fix_batch_framed(
                handle,
                framed,
                len(framed),
                opt_flags,
                workers,
                ctypes.byref(out_p),
                ctypes.byref(out_n),
            )
        )
        if rc != RUSPELL_OK:
            self._raise_status(rc, "fix_batch")
        return decode_framed_batch(self._take_bytes(out_p, out_n))

    def fix_layout_batch(
        self, handle: int, texts: Sequence[str], workers: int = 0
    ) -> list[str]:
        check_fork_safety()
        framed = encode_framed_batch(texts)
        out_p = ctypes.c_void_p()
        out_n = ctypes.c_size_t()
        rc = int(
            self._lib.ruspell_fix_layout_batch_framed(
                handle,
                framed,
                len(framed),
                workers,
                ctypes.byref(out_p),
                ctypes.byref(out_n),
            )
        )
        if rc != RUSPELL_OK:
            self._raise_status(rc, "fix_layout_batch")
        return decode_framed_batch(self._take_bytes(out_p, out_n))

    def fix_tsv_file(
        self,
        handle: int,
        in_path: str,
        out_path: str,
        *,
        col: int = 0,
        opt_flags: int = 0,
        workers: int = 0,
        keep_orig: bool = False,
    ) -> dict[str, int]:
        check_fork_safety()
        in_b = in_path.encode("utf-8")
        out_b = out_path.encode("utf-8")
        rows = ctypes.c_int64(0)
        changed = ctypes.c_int64(0)
        rc = int(
            self._lib.ruspell_fix_tsv_file(
                handle,
                in_b,
                len(in_b),
                out_b,
                len(out_b),
                col,
                opt_flags,
                workers,
                1 if keep_orig else 0,
                ctypes.byref(rows),
                ctypes.byref(changed),
            )
        )
        if rc != RUSPELL_OK:
            self._raise_status(rc, "fix_tsv")
        return {"rows": int(rows.value), "changed": int(changed.value)}


def get_native_lib(lib_path: str | Path | None = None) -> NativeLib:
    """Load and cache the NativeLib instance for the current process."""
    check_fork_safety()
    resolved = find_shared_library(lib_path)
    if resolved is None:
        raise RuSpellError(
            "Could not locate compiled libruspell shared library. "
            "Build it with `make build-lib` or pass `lib_path=...`."
        )
    key = resolved.resolve()
    cached = _LIB_CACHE.get(key)
    if cached is None:
        cached = NativeLib(key)
        _LIB_CACHE[key] = cached
    return cached
