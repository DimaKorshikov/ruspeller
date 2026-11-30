"""Generate or verify model/manifest.json (schema_version=1) for ruspell models."""
from __future__ import annotations

import argparse
import gzip
import hashlib
import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
MODEL_DIR = ROOT / "model"

SCHEMA_VERSION = 1
DEFAULT_MODEL_VERSION = "2026.11.3"
DEFAULT_ENGINE_MIN_VERSION = "0.2.0"

KNOWN_MODEL_FILES = [
    ("unigrams", ("unigrams.tsv.gz", "unigrams.tsv")),
    ("valid_words", ("valid_words.fc.gz", "valid_words.tsv.gz", "valid_words.tsv")),
    ("bigrams", ("bigrams.tsv.gz", "bigrams.tsv")),
    ("whitelist", ("whitelist.tsv.gz", "whitelist.tsv")),
    ("overrides", ("overrides.tsv.gz", "overrides.tsv")),
]

_MAX_SEMVER_CORE_INT = (1 << 31) - 1  # Safe for Go strconv.Atoi on both 32-bit and 64-bit platforms


def _is_ascii_digits(s: str) -> bool:
    return bool(s) and all("0" <= ch <= "9" for ch in s)


def _is_valid_semver_ident(s: str) -> bool:
    """Exact ASCII character-by-character match for Go isValidSemVerIdent in ruspell.go."""
    return bool(s) and all(
        ("0" <= ch <= "9") or ("A" <= ch <= "Z") or ("a" <= ch <= "z") or ch == "-"
        for ch in s
    )


def parse_semver_strict(v: str) -> tuple[int, int, int, tuple[str, ...]]:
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
    nums: list[int] = []
    for p in parts:
        if not _is_ascii_digits(p):
            raise ValueError(f"invalid semver {v!r}: non-ASCII-numeric core component {p!r}")
        if len(p) > 1 and p[0] == "0":
            raise ValueError(f"invalid semver {v!r}: leading zero in {p!r}")
        val = int(p)
        if val > _MAX_SEMVER_CORE_INT:
            raise ValueError(f"invalid semver {v!r}: core component {p!r} exceeds 32-bit int limit")
        nums.append(val)
    return nums[0], nums[1], nums[2], pre_parts


def compare_semver(a: str, b: str) -> int:
    """SemVer 2.0.0 comparison matching Go engineSatisfiesMinVersion (-1, 0, +1)."""
    amaj, amin, apat, apre = parse_semver_strict(a)
    bmaj, bmin, bpat, bpre = parse_semver_strict(b)
    if (amaj, amin, apat) != (bmaj, bmin, bpat):
        return -1 if (amaj, amin, apat) < (bmaj, bmin, bpat) else 1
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
            return -1 if int(ai) < int(bi) else 1
        if a_num != b_num:
            return -1 if a_num else 1
        return -1 if ai < bi else 1
    if len(apre) != len(bpre):
        return -1 if len(apre) < len(bpre) else 1
    return 0


def required_engine_min_version(files: dict[str, str]) -> str:
    return "0.2.0" if "bigrams" in files else "0.1.0"


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def count_entries(path: Path) -> int:
    opener = gzip.open if path.suffix == ".gz" else open
    cnt = 0
    with opener(path, "rt", encoding="utf-8") as f:
        for line in f:
            s = line.strip()
            if not s or s.startswith("#"):
                continue
            cnt += 1
    return cnt


def build_manifest(
    model_dir: Path,
    *,
    model_version: str = DEFAULT_MODEL_VERSION,
    engine_min_version: str = DEFAULT_ENGINE_MIN_VERSION,
    provenance: dict | None = None,
) -> dict:
    files: dict[str, str] = {}
    counts: dict[str, int] = {}
    sha256: dict[str, str] = {}

    for key, candidates in KNOWN_MODEL_FILES:
        for fname in candidates:
            p = model_dir / fname
            if p.exists():
                files[key] = fname
                counts[key] = count_entries(p)
                sha256[fname] = sha256_file(p)
                break

    if "unigrams" not in files:
        raise FileNotFoundError(f"Missing required unigrams.tsv.gz in {model_dir}")

    min_needed = required_engine_min_version(files)
    if compare_semver(engine_min_version, min_needed) < 0:
        raise ValueError(
            f"engine_min_version={engine_min_version!r} is lower than required {min_needed!r} "
            f"for files {sorted(files)}"
        )

    manifest: dict = {
        "schema_version": SCHEMA_VERSION,
        "model_version": model_version,
        "engine_min_version": engine_min_version,
        "files": files,
        "counts": counts,
        "sha256": sha256,
    }
    if provenance:
        manifest["provenance"] = provenance
    return manifest


def main() -> int:
    parser = argparse.ArgumentParser(description="Generate or verify ruspell model/manifest.json")
    parser.add_argument("--model-dir", type=Path, default=MODEL_DIR)
    parser.add_argument("--model-version", default=None, help="Explicit model_version (defaults to preserving existing manifest value)")
    parser.add_argument("--engine-min-version", default=None, help="Explicit engine_min_version (defaults to preserving existing value, >=0.2.0 if bigrams present)")
    parser.add_argument("--check", action="store_true", help="Verify existing manifest.json matches files on disk")
    args = parser.parse_args()

    out_path = args.model_dir / "manifest.json"
    existing_data: dict | None = None
    existing_prov = None
    if out_path.exists():
        try:
            existing_data = json.loads(out_path.read_text(encoding="utf-8"))
            existing_prov = existing_data.get("provenance")
        except Exception:
            existing_data = None
            existing_prov = None

    resolved_model_ver = args.model_version or (
        str(existing_data.get("model_version")) if isinstance(existing_data, dict) and existing_data.get("model_version") else DEFAULT_MODEL_VERSION
    )
    probe = build_manifest(
        args.model_dir,
        model_version=resolved_model_ver,
        engine_min_version=DEFAULT_ENGINE_MIN_VERSION,
        provenance=existing_prov,
    )
    min_needed = required_engine_min_version(probe["files"])
    if args.engine_min_version is not None:
        resolved_engine_min = args.engine_min_version
    elif isinstance(existing_data, dict) and existing_data.get("engine_min_version"):
        cur_min = str(existing_data["engine_min_version"])
        try:
            resolved_engine_min = cur_min if compare_semver(cur_min, min_needed) >= 0 else min_needed
        except ValueError:
            resolved_engine_min = min_needed
    else:
        resolved_engine_min = min_needed

    if not args.check:
        try:
            manifest = build_manifest(
                args.model_dir,
                model_version=resolved_model_ver,
                engine_min_version=resolved_engine_min,
                provenance=existing_prov,
            )
        except ValueError as exc:
            print(f"[manifest] FAIL: {exc}", file=sys.stderr)
            return 1
        out_path.write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        print(f"[manifest] Wrote {out_path}: {json.dumps(manifest['counts'], ensure_ascii=False)}")
        return 0

    try:
        manifest = build_manifest(
            args.model_dir,
            model_version=resolved_model_ver,
            engine_min_version=resolved_engine_min,
            provenance=existing_prov,
        )
    except ValueError as exc:
        print(f"[manifest] FAIL: {exc}", file=sys.stderr)
        return 1

    if args.check:
        if not out_path.exists():
            print(f"[manifest] FAIL: {out_path} does not exist", file=sys.stderr)
            return 1
        existing = json.loads(out_path.read_text(encoding="utf-8"))
        for field in ("schema_version", "files", "counts", "sha256"):
            if existing.get(field) != manifest.get(field):
                print(f"[manifest] FAIL: mismatch in {field}", file=sys.stderr)
                return 1
        if not str(existing.get("model_version", "")).strip():
            print("[manifest] FAIL: missing model_version", file=sys.stderr)
            return 1
        if args.model_version and existing.get("model_version") != args.model_version:
            print(f"[manifest] FAIL: model_version mismatch ({existing.get('model_version')} != {args.model_version})", file=sys.stderr)
            return 1
        existing_min = str(existing.get("engine_min_version", ""))
        try:
            if not existing_min or compare_semver(existing_min, min_needed) < 0:
                print(
                    f"[manifest] FAIL: engine_min_version={existing_min!r} is lower than required {min_needed!r} for files {sorted(manifest['files'])}",
                    file=sys.stderr,
                )
                return 1
        except ValueError as exc:
            print(f"[manifest] FAIL: invalid engine_min_version: {exc}", file=sys.stderr)
            return 1
        if args.engine_min_version and existing_min != args.engine_min_version:
            print(f"[manifest] FAIL: engine_min_version mismatch ({existing_min} != {args.engine_min_version})", file=sys.stderr)
            return 1
        # Verify explicit licensing provenance and quantization grid when declared
        prov = existing.get("provenance") or {}
        file_lic = prov.get("file_licenses") or {}
        if not prov.get("model_data_license") or not file_lic:
            print("[manifest] FAIL: missing model_data_license / file_licenses in provenance", file=sys.stderr)
            return 1
        for key, fname in existing.get("files", {}).items():
            if fname not in file_lic:
                print(f"[manifest] FAIL: missing file_licenses entry for {key} ({fname})", file=sys.stderr)
                return 1
        qspec = prov.get("quantization")
        if isinstance(qspec, dict) and isinstance(qspec.get("levels"), list):
            allowed = set(int(x) for x in qspec["levels"])
            for key, col_idx in (("unigrams", 1), ("bigrams", 2)):
                fname = existing["files"].get(key)
                if not fname:
                    continue
                fpath = args.model_dir / fname
                opener = gzip.open if fpath.suffix == ".gz" else open
                distinct_vals: set[int] = set()
                with opener(fpath, "rt", encoding="utf-8") as f:
                    for line in f:
                        s = line.strip()
                        if not s or s.startswith("#"):
                            continue
                        parts = s.split("\t")
                        if len(parts) <= col_idx:
                            print(f"[manifest] FAIL: missing frequency column in {fname}", file=sys.stderr)
                            return 1
                        val = int(parts[col_idx])
                        if val not in allowed:
                            print(f"[manifest] FAIL: frequency {val} in {fname} not in declared quantization levels", file=sys.stderr)
                            return 1
                        distinct_vals.add(val)
                if len(distinct_vals) > len(allowed):
                    print(f"[manifest] FAIL: distinct frequencies in {fname} exceed quantization levels", file=sys.stderr)
                    return 1
        print(f"[manifest] OK: {out_path} verified ({manifest['counts']})")
        return 0

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
