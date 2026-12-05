"""High-level zero-dependency Python client for ruspell (native Go C-ABI)."""
from __future__ import annotations

import json
import os
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Iterable, Mapping

from ._native import (
    EXPECTED_ABI_VERSION,
    MAX_C_INT,
    OPT_BY_WORDS,
    OPT_CHECK_DIGITS,
    OPT_CHECK_ROMAN_NUMERALS,
    OPT_CHECK_URLS,
    OPT_DISABLE_BIGRAMS,
    OPT_DISABLE_LAYOUT,
    OPT_DISABLE_MERGE,
    OPT_DISABLE_REAL_WORD_CONTEXT,
    OPT_DISABLE_RU_TO_EN_LAYOUT,
    OPT_DISABLE_SEGMENTATION,
    OPT_DISABLE_SPLIT,
    OPT_DISABLE_TYPOS,
    OPT_FIND_REPEAT_WORDS,
    OPT_IGNORE_LATIN,
    OPT_IGNORE_UPPERCASE,
    OPT_PROFILE_BALANCED,
    NativeLib,
    RuSpellError,
    RuSpellVersionError,
    find_model_dir,
    get_native_lib,
)

PACKAGE_VERSION = "0.5.0"
MODEL_SCHEMA_VERSION = 1

DEFAULT_FIX_BATCH_CHUNK_SIZE = 8192
DEFAULT_LAYOUT_BATCH_CHUNK_SIZE = 16384


def _is_ascii_digits(s: str) -> bool:
    return bool(s) and all("0" <= ch <= "9" for ch in s)


def _is_valid_semver_ident(s: str) -> bool:
    return bool(s) and all(
        ("0" <= ch <= "9") or ("A" <= ch <= "Z") or ("a" <= ch <= "z") or ch == "-"
        for ch in s
    )


def _compare_ascii_num(a: str, b: str) -> int:
    """Overflow-safe comparison of arbitrary-length non-negative ASCII integers without leading zeros."""
    if len(a) != len(b):
        return -1 if len(a) < len(b) else 1
    if a == b:
        return 0
    return -1 if a < b else 1


def parse_semver_strict(v: str) -> tuple[str, str, str, tuple[str, ...]]:
    """Strict SemVer 2.0.0 parser matching Go parseSemVerStrict in ruspell.go (ASCII only)."""
    if not isinstance(v, str) or not v or v.strip() != v:
        raise ValueError(f"invalid semver {v!r}: empty or unexpected whitespace")
    s = v
    if "+" in s:
        s, build = s.split("+", 1)
        if not build:
            raise ValueError(f"invalid semver {v!r}: empty build metadata")
        for ident in build.split("."):
            if not _is_valid_semver_ident(ident):
                raise ValueError(f"invalid semver {v!r}: bad build metadata {ident!r}")
    pre_parts: tuple[str, ...] = ()
    if "-" in s:
        s, pre = s.split("-", 1)
        if not pre:
            raise ValueError(f"invalid semver {v!r}: empty prerelease")
        raw_pre = pre.split(".")
        for ident in raw_pre:
            if not _is_valid_semver_ident(ident):
                raise ValueError(f"invalid semver {v!r}: bad prerelease {ident!r}")
            if _is_ascii_digits(ident) and len(ident) > 1 and ident[0] == "0":
                raise ValueError(f"invalid semver {v!r}: numeric prerelease leading zero {ident!r}")
        pre_parts = tuple(raw_pre)
    parts = s.split(".")
    if len(parts) != 3:
        raise ValueError(f"invalid semver {v!r}: expected MAJOR.MINOR.PATCH")
    for p in parts:
        if not _is_ascii_digits(p):
            raise ValueError(f"invalid semver {v!r}: non-ASCII-numeric core component {p!r}")
        if len(p) > 1 and p[0] == "0":
            raise ValueError(f"invalid semver {v!r}: leading zero in {p!r}")
    return parts[0], parts[1], parts[2], pre_parts


def compare_semver(a: str, b: str) -> int:
    """SemVer 2.0.0 precedence comparison matching Go engineSatisfiesMinVersion (-1, 0, +1)."""
    amaj, amin, apat, apre = parse_semver_strict(a)
    bmaj, bmin, bpat, bpre = parse_semver_strict(b)
    for ca, cb in ((amaj, bmaj), (amin, bmin), (apat, bpat)):
        c = _compare_ascii_num(ca, cb)
        if c != 0:
            return c
    if not apre and not bpre:
        return 0
    if not apre:
        return 1
    if not bpre:
        return -1
    for ai, bi in zip(apre, bpre):
        if ai == bi:
            continue
        a_num, b_num = _is_ascii_digits(ai), _is_ascii_digits(bi)
        if a_num and b_num:
            return _compare_ascii_num(ai, bi)
        if a_num != b_num:
            return -1 if a_num else 1
        return -1 if ai < bi else 1
    if len(apre) != len(bpre):
        return -1 if len(apre) < len(bpre) else 1
    return 0


def _normalize_workers(workers: int) -> int:
    if isinstance(workers, bool) or not isinstance(workers, int):
        raise TypeError(f"workers must be int, got {type(workers).__name__}")
    if workers > 256:
        raise ValueError(f"workers must be <= 256, got {workers}")
    return 0 if workers <= 0 else workers


def _encode_opt_flags(
    *,
    profile: str = "safe",
    disable_layout: bool = False,
    disable_ru_to_en_layout: bool = False,
    disable_typos: bool = False,
    disable_bigrams: bool = False,
    disable_real_word_context: bool = False,
    disable_segmentation: bool = False,
    disable_split: bool = False,
    disable_merge: bool = False,
    by_words: bool = False,
    check_digits: bool = False,
    check_urls: bool = False,
    check_roman_numerals: bool = False,
    ignore_uppercase: bool = False,
    ignore_latin: bool = False,
    find_repeat_words: bool = False,
) -> int:
    prof = profile.strip().lower()
    if prof not in ("safe", "balanced"):
        raise ValueError(f"profile must be 'safe' or 'balanced', got {profile!r}")
    flags = 0
    if prof == "balanced":
        flags |= OPT_PROFILE_BALANCED
    if disable_layout:
        flags |= OPT_DISABLE_LAYOUT
    if disable_ru_to_en_layout:
        flags |= OPT_DISABLE_RU_TO_EN_LAYOUT
    if disable_typos:
        flags |= OPT_DISABLE_TYPOS
    if disable_bigrams:
        flags |= OPT_DISABLE_BIGRAMS
    if disable_real_word_context:
        flags |= OPT_DISABLE_REAL_WORD_CONTEXT
    if disable_segmentation:
        flags |= OPT_DISABLE_SEGMENTATION
    if disable_split:
        flags |= OPT_DISABLE_SPLIT
    if disable_merge:
        flags |= OPT_DISABLE_MERGE
    if by_words:
        flags |= OPT_BY_WORDS
    if check_digits:
        flags |= OPT_CHECK_DIGITS
    if check_urls:
        flags |= OPT_CHECK_URLS
    if check_roman_numerals:
        flags |= OPT_CHECK_ROMAN_NUMERALS
    if ignore_uppercase:
        flags |= OPT_IGNORE_UPPERCASE
    if ignore_latin:
        flags |= OPT_IGNORE_LATIN
    if find_repeat_words:
        flags |= OPT_FIND_REPEAT_WORDS
    return flags


@dataclass(frozen=True)
class Candidate:
    """Scored spelling suggestion."""

    word: str
    cost: float
    score: float
    freq: int


@dataclass(frozen=True)
class Correction:
    """Single detected issue and proposed replacement with UTF-8, code-point, and UTF-16 spans."""

    code: int
    kind: str
    pos: int
    len: int
    row: int
    col: int
    byte_start: int
    byte_end: int
    utf16_pos: int
    utf16_len: int
    word: str
    corrected: str
    confidence: float
    candidates: tuple[str, ...] = field(default_factory=tuple)
    details: tuple[Candidate, ...] = field(default_factory=tuple)
    in_vocab: bool = False


@dataclass(frozen=True)
class CheckResult:
    """Structured output of RuSpell.check()."""

    original: str
    corrected: str
    changed: bool
    corrections: tuple[Correction, ...] = field(default_factory=tuple)


class RuSpell:
    """Precision-first (Zero-Harm) Russian spellchecker, layout fixer, and segmenter.

    Backed by the native Go C-shared library (`libruspell`) with zero pip dependencies.
    Supports context-manager lifecycle, zero-copy `with_whitelist` / `with_overrides`
    clones, chunked parallel `fix_batch`, and pure-Go streaming `fix_tsv`.
    """

    def __init__(
        self,
        model_dir: str | os.PathLike[str] | None = None,
        *,
        whitelist: Iterable[str] | None = None,
        whitelist_file: str | os.PathLike[str] | None = None,
        overrides: Mapping[str, str] | None = None,
        overrides_file: str | os.PathLike[str] | None = None,
        profile: str = "safe",
        min_version: str | None = None,
        strict_version: bool = False,
        lib_path: str | os.PathLike[str] | None = None,
        _native: NativeLib | None = None,
        _handle: int | None = None,
        _resolved_model_dir: str | None = None,
    ) -> None:
        if profile.strip().lower() not in ("safe", "balanced"):
            raise ValueError(f"profile must be 'safe' or 'balanced', got {profile!r}")
        self._profile = profile.strip().lower()
        self._handle: int = 0
        self._lib: NativeLib | None = None
        self._model_dir: str = ""

        lib = _native if _native is not None else get_native_lib(lib_path)
        if lib.abi_version != EXPECTED_ABI_VERSION:
            raise RuSpellVersionError(
                f"Incompatible libruspell ABI {lib.abi_version} != {EXPECTED_ABI_VERSION}"
            )
        if strict_version and compare_semver(lib.version, PACKAGE_VERSION) != 0:
            raise RuSpellVersionError(
                f"ruspell version mismatch: python={PACKAGE_VERSION} != libruspell={lib.version}. "
                "Rebuild libruspell with `make build-lib`."
            )
        if min_version is not None and compare_semver(lib.version, min_version) < 0:
            raise RuSpellVersionError(
                f"ruspell library version {lib.version} is lower than required min_version={min_version}"
            )

        self._lib = lib

        if _handle is not None:
            self._handle = _handle
            self._model_dir = _resolved_model_dir or ""
            return

        if model_dir == "none":
            h = lib.new_engine()
            resolved_dir = ""
        else:
            found = find_model_dir(model_dir)
            if found is None:
                raise RuSpellError(
                    f"Could not locate ruspell model directory (model_dir={model_dir!r}). "
                    "Pass model_dir='path/to/model' or model_dir='none' for layout-only mode."
                )
            resolved_dir = str(found.resolve())
            h = lib.load_engine(resolved_dir)

        self._handle = h
        self._model_dir = resolved_dir

        try:
            if self._profile == "balanced":
                nh = lib.with_options(self._handle, OPT_PROFILE_BALANCED)
                lib.free_engine(self._handle)
                self._handle = nh
            if whitelist_file is not None:
                nh = lib.with_whitelist_file(self._handle, str(Path(whitelist_file)))
                lib.free_engine(self._handle)
                self._handle = nh
            if whitelist is not None:
                words_str = "\n".join(str(w) for w in whitelist)
                nh = lib.with_whitelist(self._handle, words_str)
                lib.free_engine(self._handle)
                self._handle = nh
            if overrides_file is not None:
                nh = lib.with_overrides_file(self._handle, str(Path(overrides_file)))
                lib.free_engine(self._handle)
                self._handle = nh
            if overrides is not None:
                payload = json.dumps(dict(overrides), ensure_ascii=False)
                nh = lib.with_overrides_json(self._handle, payload)
                lib.free_engine(self._handle)
                self._handle = nh
        except Exception:
            self.close()
            raise

    def _require_open(self) -> tuple[NativeLib, int]:
        if self._handle <= 0 or self._lib is None:
            raise RuSpellError("RuSpell engine is closed")
        return self._lib, self._handle

    def close(self) -> None:
        """Release the underlying native engine handle (idempotent and fork-safe)."""
        h = self._handle
        lib = self._lib
        self._handle = 0
        if h > 0 and lib is not None:
            lib.free_engine(h)

    def __enter__(self) -> "RuSpell":
        self._require_open()
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        self.close()

    def __del__(self) -> None:
        try:
            self.close()
        except Exception:
            pass

    @property
    def closed(self) -> bool:
        return self._handle <= 0

    @property
    def backend(self) -> str:
        return "native"

    @property
    def abi_version(self) -> int:
        lib, _ = self._require_open()
        return lib.abi_version

    @property
    def library_version(self) -> str:
        lib, _ = self._require_open()
        return lib.version

    @property
    def package_version(self) -> str:
        return PACKAGE_VERSION

    @property
    def model_dir(self) -> str:
        return self._model_dir

    @property
    def profile(self) -> str:
        return self._profile

    @property
    def manifest(self) -> dict[str, Any] | None:
        lib, h = self._require_open()
        info = lib.stats_json(h)
        m = info.get("manifest")
        return dict(m) if isinstance(m, dict) else None

    @property
    def model_version(self) -> str:
        m = self.manifest
        if m and m.get("model_version"):
            return str(m["model_version"])
        return str(self.stats().get("model_version") or "")

    @property
    def fingerprint(self) -> str:
        """Deterministic SHA-256 fingerprint of engine version, model checksums, and overlays."""
        lib, h = self._require_open()
        return str(lib.stats_json(h).get("fingerprint") or "")

    def stats(self) -> dict[str, Any]:
        """Return loaded model and overlay statistics."""
        lib, h = self._require_open()
        return dict(lib.stats_json(h).get("stats") or {})

    def version_info(self) -> dict[str, Any]:
        """Return complete version, ABI, library path, fingerprint, and model manifest metadata."""
        lib, h = self._require_open()
        raw = lib.stats_json(h)
        manifest = raw.get("manifest")
        return {
            "backend": "native",
            "package_version": PACKAGE_VERSION,
            "library_version": lib.version,
            "abi_version": lib.abi_version,
            "model_schema_version": int(raw.get("model_schema_version", MODEL_SCHEMA_VERSION)),
            "profile": self._profile,
            "fingerprint": str(raw.get("fingerprint") or ""),
            "model_dir": self._model_dir,
            "model_version": (manifest or {}).get("model_version", ""),
            "engine_min_version": (manifest or {}).get("engine_min_version", ""),
            "lib_path": str(lib.path),
            "stats": raw.get("stats") or {},
            "manifest": manifest,
        }

    def with_whitelist(self, words: Iterable[str]) -> "RuSpell":
        """Return a zero-copy clone sharing base model arenas with additional whitelisted words."""
        lib, h = self._require_open()
        words_str = "\n".join(str(w) for w in words)
        nh = lib.with_whitelist(h, words_str)
        return RuSpell(
            profile=self._profile,
            _native=lib,
            _handle=nh,
            _resolved_model_dir=self._model_dir,
        )

    def with_whitelist_file(self, path: str | os.PathLike[str]) -> "RuSpell":
        """Return a zero-copy clone loading a plain or gzip word list from disk."""
        lib, h = self._require_open()
        nh = lib.with_whitelist_file(h, str(Path(path)))
        return RuSpell(
            profile=self._profile,
            _native=lib,
            _handle=nh,
            _resolved_model_dir=self._model_dir,
        )

    def with_overrides(self, mapping: Mapping[str, str]) -> "RuSpell":
        """Return a zero-copy clone sharing base model arenas with deterministic word overrides."""
        lib, h = self._require_open()
        payload = json.dumps(dict(mapping), ensure_ascii=False)
        nh = lib.with_overrides_json(h, payload)
        return RuSpell(
            profile=self._profile,
            _native=lib,
            _handle=nh,
            _resolved_model_dir=self._model_dir,
        )

    def with_overrides_file(self, path: str | os.PathLike[str]) -> "RuSpell":
        """Return a zero-copy clone loading a plain or gzip `src<TAB>dst` overrides TSV."""
        lib, h = self._require_open()
        nh = lib.with_overrides_file(h, str(Path(path)))
        return RuSpell(
            profile=self._profile,
            _native=lib,
            _handle=nh,
            _resolved_model_dir=self._model_dir,
        )

    def fix(
        self,
        text: str,
        *,
        profile: str | None = None,
        disable_layout: bool = False,
        disable_ru_to_en_layout: bool = False,
        disable_typos: bool = False,
        disable_bigrams: bool = False,
        disable_real_word_context: bool = False,
        disable_segmentation: bool = False,
        disable_split: bool = False,
        disable_merge: bool = False,
        by_words: bool = False,
        check_digits: bool = False,
        check_urls: bool = False,
        check_roman_numerals: bool = False,
        ignore_uppercase: bool = False,
        ignore_latin: bool = False,
        find_repeat_words: bool = False,
    ) -> str:
        """Fix layout, segmentation, and spelling typos in text."""
        if not isinstance(text, str):
            raise TypeError(f"text must be str, got {type(text).__name__}")
        lib, h = self._require_open()
        flags = _encode_opt_flags(
            profile=profile or self._profile,
            disable_layout=disable_layout,
            disable_ru_to_en_layout=disable_ru_to_en_layout,
            disable_typos=disable_typos,
            disable_bigrams=disable_bigrams,
            disable_real_word_context=disable_real_word_context,
            disable_segmentation=disable_segmentation,
            disable_split=disable_split,
            disable_merge=disable_merge,
            by_words=by_words,
            check_digits=check_digits,
            check_urls=check_urls,
            check_roman_numerals=check_roman_numerals,
            ignore_uppercase=ignore_uppercase,
            ignore_latin=ignore_latin,
            find_repeat_words=find_repeat_words,
        )
        return lib.fix(h, text, flags)

    def fix_layout(self, text: str) -> str:
        """Fix EN↔RU keyboard layout errors while keeping spelling untouched."""
        if not isinstance(text, str):
            raise TypeError(f"text must be str, got {type(text).__name__}")
        lib, h = self._require_open()
        return lib.fix_layout(h, text)

    def in_vocab(self, word: str) -> bool:
        """Return True if a single word is known to the loaded model or active whitelist.

        Empty strings, multi-word strings with internal whitespace, and strings containing
        NUL bytes return False. Lookup in the protective valid_words layer uses a compact
        48-bit fingerprint filter (probabilistic with negligible collision probability).
        """
        if not isinstance(word, str):
            raise TypeError(f"word must be str, got {type(word).__name__}")
        lib, h = self._require_open()
        return lib.in_vocab(h, word)

    def check(
        self,
        text: str,
        *,
        profile: str | None = None,
        disable_layout: bool = False,
        disable_ru_to_en_layout: bool = False,
        disable_typos: bool = False,
        disable_bigrams: bool = False,
        disable_real_word_context: bool = False,
        disable_segmentation: bool = False,
        disable_split: bool = False,
        disable_merge: bool = False,
        by_words: bool = False,
        check_digits: bool = False,
        check_urls: bool = False,
        check_roman_numerals: bool = False,
        ignore_uppercase: bool = False,
        ignore_latin: bool = False,
        find_repeat_words: bool = False,
    ) -> CheckResult:
        """Run full spell/layout/segmentation analysis and return structured Correction spans."""
        if not isinstance(text, str):
            raise TypeError(f"text must be str, got {type(text).__name__}")
        lib, h = self._require_open()
        flags = _encode_opt_flags(
            profile=profile or self._profile,
            disable_layout=disable_layout,
            disable_ru_to_en_layout=disable_ru_to_en_layout,
            disable_typos=disable_typos,
            disable_bigrams=disable_bigrams,
            disable_real_word_context=disable_real_word_context,
            disable_segmentation=disable_segmentation,
            disable_split=disable_split,
            disable_merge=disable_merge,
            by_words=by_words,
            check_digits=check_digits,
            check_urls=check_urls,
            check_roman_numerals=check_roman_numerals,
            ignore_uppercase=ignore_uppercase,
            ignore_latin=ignore_latin,
            find_repeat_words=find_repeat_words,
        )
        raw = lib.check_json(h, text, flags)
        corrs: list[Correction] = []
        for item in raw.get("corrections") or ():
            dets = tuple(
                Candidate(
                    word=str(d.get("word", "")),
                    cost=float(d.get("cost", 0.0)),
                    score=float(d.get("score", 0.0)),
                    freq=int(d.get("freq", 0)),
                )
                for d in (item.get("details") or ())
            )
            corrs.append(
                Correction(
                    code=int(item.get("code", 1)),
                    kind=str(item.get("kind", "")),
                    pos=int(item.get("pos", 0)),
                    len=int(item.get("len", 0)),
                    row=int(item.get("row", 0)),
                    col=int(item.get("col", 0)),
                    byte_start=int(item.get("byte_start", 0)),
                    byte_end=int(item.get("byte_end", 0)),
                    utf16_pos=int(item.get("utf16_pos", 0)),
                    utf16_len=int(item.get("utf16_len", 0)),
                    word=str(item.get("word", "")),
                    corrected=str(item.get("corrected", "")),
                    confidence=float(item.get("confidence", 0.0)),
                    candidates=tuple(str(s) for s in (item.get("s") or ())),
                    details=dets,
                    in_vocab=bool(item.get("in_vocab", False)),
                )
            )
        return CheckResult(
            original=str(raw.get("original", text)),
            corrected=str(raw.get("corrected", text)),
            changed=bool(raw.get("changed", False)),
            corrections=tuple(corrs),
        )

    def fix_batch(
        self,
        texts: Iterable[str],
        *,
        chunk_size: int = DEFAULT_FIX_BATCH_CHUNK_SIZE,
        workers: int = 0,
        profile: str | None = None,
        disable_layout: bool = False,
        disable_ru_to_en_layout: bool = False,
        disable_typos: bool = False,
        disable_bigrams: bool = False,
        disable_real_word_context: bool = False,
        disable_segmentation: bool = False,
        disable_split: bool = False,
        disable_merge: bool = False,
        by_words: bool = False,
        check_digits: bool = False,
        check_urls: bool = False,
        check_roman_numerals: bool = False,
        ignore_uppercase: bool = False,
        ignore_latin: bool = False,
        find_repeat_words: bool = False,
    ) -> list[str]:
        """Fix a stream/list of texts in chunked parallel Go goroutines (lossless for \\n and \\x00)."""
        if isinstance(chunk_size, bool) or not isinstance(chunk_size, int) or chunk_size <= 0:
            raise ValueError(f"chunk_size must be a positive int, got {chunk_size!r}")
        w = _normalize_workers(workers)
        lib, h = self._require_open()
        flags = _encode_opt_flags(
            profile=profile or self._profile,
            disable_layout=disable_layout,
            disable_ru_to_en_layout=disable_ru_to_en_layout,
            disable_typos=disable_typos,
            disable_bigrams=disable_bigrams,
            disable_real_word_context=disable_real_word_context,
            disable_segmentation=disable_segmentation,
            disable_split=disable_split,
            disable_merge=disable_merge,
            by_words=by_words,
            check_digits=check_digits,
            check_urls=check_urls,
            check_roman_numerals=check_roman_numerals,
            ignore_uppercase=ignore_uppercase,
            ignore_latin=ignore_latin,
            find_repeat_words=find_repeat_words,
        )
        out: list[str] = []
        chunk: list[str] = []
        for t in texts:
            if not isinstance(t, str):
                raise TypeError(f"batch item must be str, got {type(t).__name__}")
            chunk.append(t)
            if len(chunk) >= chunk_size:
                out.extend(lib.fix_batch(h, chunk, flags, w))
                chunk.clear()
        if chunk:
            out.extend(lib.fix_batch(h, chunk, flags, w))
        return out

    def fix_layout_batch(
        self,
        texts: Iterable[str],
        *,
        chunk_size: int = DEFAULT_LAYOUT_BATCH_CHUNK_SIZE,
        workers: int = 0,
    ) -> list[str]:
        """Fix EN↔RU keyboard layout across an iterable of texts in chunked parallel Go goroutines."""
        if isinstance(chunk_size, bool) or not isinstance(chunk_size, int) or chunk_size <= 0:
            raise ValueError(f"chunk_size must be a positive int, got {chunk_size!r}")
        w = _normalize_workers(workers)
        lib, h = self._require_open()
        out: list[str] = []
        chunk: list[str] = []
        for t in texts:
            if not isinstance(t, str):
                raise TypeError(f"batch item must be str, got {type(t).__name__}")
            chunk.append(t)
            if len(chunk) >= chunk_size:
                out.extend(lib.fix_layout_batch(h, chunk, w))
                chunk.clear()
        if chunk:
            out.extend(lib.fix_layout_batch(h, chunk, w))
        return out

    def fix_tsv(
        self,
        in_path: str | os.PathLike[str],
        out_path: str | os.PathLike[str],
        *,
        col: int = 0,
        workers: int = 0,
        keep_orig: bool = False,
        profile: str | None = None,
        disable_layout: bool = False,
        disable_ru_to_en_layout: bool = False,
        disable_typos: bool = False,
        disable_bigrams: bool = False,
        disable_real_word_context: bool = False,
        disable_segmentation: bool = False,
        disable_split: bool = False,
        disable_merge: bool = False,
        by_words: bool = False,
        check_digits: bool = False,
        check_urls: bool = False,
        check_roman_numerals: bool = False,
        ignore_uppercase: bool = False,
        ignore_latin: bool = False,
        find_repeat_words: bool = False,
    ) -> dict[str, int]:
        """Process a TSV file end-to-end in Go with bounded memory and deterministic line order."""
        if isinstance(col, bool) or not isinstance(col, int) or col < 0 or col > MAX_C_INT:
            raise ValueError(f"col must be an int in [0..{MAX_C_INT}], got {col!r}")
        w = _normalize_workers(workers)
        lib, h = self._require_open()
        flags = _encode_opt_flags(
            profile=profile or self._profile,
            disable_layout=disable_layout,
            disable_ru_to_en_layout=disable_ru_to_en_layout,
            disable_typos=disable_typos,
            disable_bigrams=disable_bigrams,
            disable_real_word_context=disable_real_word_context,
            disable_segmentation=disable_segmentation,
            disable_split=disable_split,
            disable_merge=disable_merge,
            by_words=by_words,
            check_digits=check_digits,
            check_urls=check_urls,
            check_roman_numerals=check_roman_numerals,
            ignore_uppercase=ignore_uppercase,
            ignore_latin=ignore_latin,
            find_repeat_words=find_repeat_words,
        )
        return lib.fix_tsv_file(
            h,
            str(Path(in_path)),
            str(Path(out_path)),
            col=col,
            opt_flags=flags,
            workers=w,
            keep_orig=keep_orig,
        )
