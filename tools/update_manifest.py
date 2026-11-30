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
DEFAULT_MODEL_VERSION = "2026.11.2"
DEFAULT_ENGINE_MIN_VERSION = "0.1.0"

KNOWN_MODEL_FILES = [
    ("unigrams", ("unigrams.tsv.gz", "unigrams.tsv")),
    ("valid_words", ("valid_words.fc.gz", "valid_words.tsv.gz", "valid_words.tsv")),
    ("bigrams", ("bigrams.tsv.gz", "bigrams.tsv")),
    ("whitelist", ("whitelist.tsv.gz", "whitelist.tsv")),
    ("overrides", ("overrides.tsv.gz", "overrides.tsv")),
]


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
    parser.add_argument("--model-version", default=DEFAULT_MODEL_VERSION)
    parser.add_argument("--engine-min-version", default=DEFAULT_ENGINE_MIN_VERSION)
    parser.add_argument("--check", action="store_true", help="Verify existing manifest.json matches files on disk")
    args = parser.parse_args()

    out_path = args.model_dir / "manifest.json"
    existing_prov = None
    if out_path.exists():
        try:
            existing_data = json.loads(out_path.read_text(encoding="utf-8"))
            existing_prov = existing_data.get("provenance")
        except Exception:
            existing_prov = None

    manifest = build_manifest(
        args.model_dir,
        model_version=args.model_version,
        engine_min_version=args.engine_min_version,
        provenance=existing_prov,
    )

    if args.check:
        if not out_path.exists():
            print(f"[manifest] FAIL: {out_path} does not exist", file=sys.stderr)
            return 1
        existing = json.loads(out_path.read_text(encoding="utf-8"))
        for field in ("schema_version", "files", "counts", "sha256"):
            if existing.get(field) != manifest.get(field):
                print(f"[manifest] FAIL: mismatch in {field}", file=sys.stderr)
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

    out_path.write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"[manifest] Wrote {out_path}: {json.dumps(manifest['counts'], ensure_ascii=False)}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
