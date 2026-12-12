"""Pre-release consistency & open-source hygiene check for ruspell.

Zero external dependencies (Python stdlib only). Checks:
1. Single-source version / ABI / model schema consistency across Go, Python (when present),
   model/manifest.json, README.md, and CHANGELOG.md.
2. Model manifest checksums (SHA-256) and entry counts.
   In release mode (non -dev version or --strict), missing model/manifest.json or
   missing benchmarks/results.json + benchmarks/RESULTS.md FAILS the check.
3. Synchronization of benchmarks/results.json and README.md / benchmarks/RESULTS.md
   plus mandatory Zero-Harm Broken Rate gate.
4. Keep a Changelog structure (dated release header + comparison link for non-dev versions).
5. Repository hygiene (no tracked binaries, private artifacts, or local absolute paths).
"""
from __future__ import annotations

import argparse
import ast
import gzip
import hashlib
import importlib.util
import json
import re
import subprocess
import sys
from pathlib import Path

try:
    import tomllib  # type: ignore[import-not-found]
except ImportError:  # pragma: no cover - Python < 3.11 fallback
    tomllib = None  # type: ignore[assignment]

ROOT = Path(__file__).resolve().parents[1]
SEMVER_TOKEN = r"\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?"


def parse_semver(v: str) -> tuple[int, int, int, str]:
    m = re.fullmatch(r"(\d+)\.(\d+)\.(\d+)(?:-(.+))?", v.strip())
    if not m:
        raise ValueError(f"Invalid SemVer: {v!r}")
    return int(m.group(1)), int(m.group(2)), int(m.group(3)), m.group(4) or ""


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def count_tsv_entries(path: Path) -> int:
    opener = gzip.open if path.suffix == ".gz" else open
    cnt = 0
    with opener(path, "rt", encoding="utf-8") as f:
        for line in f:
            s = line.strip()
            if not s or s.startswith("#"):
                continue
            cnt += 1
    return cnt


def check_versions(errors: list[str], root: Path = ROOT) -> tuple[str, int, int]:
    version_go = (root / "version.go").read_text(encoding="utf-8")
    m_ver = re.search(r'Version\s*=\s*"([^"]+)"', version_go)
    m_abi = re.search(r"ABIVersion\s*=\s*(\d+)", version_go)
    m_schema = re.search(r"ModelSchemaVersion\s*=\s*(\d+)", version_go)
    if not (m_ver and m_abi and m_schema):
        errors.append("version.go: missing Version / ABIVersion / ModelSchemaVersion")
        return "", 0, 0

    go_ver = m_ver.group(1)
    go_abi = int(m_abi.group(1))
    go_schema = int(m_schema.group(1))
    try:
        parse_semver(go_ver)
    except ValueError as exc:
        errors.append(f"version.go: {exc}")

    pyproject_path = root / "pyproject.toml"
    if pyproject_path.exists():
        pyproject = pyproject_path.read_text(encoding="utf-8")
        m_pyp = re.search(r'(?m)^version\s*=\s*"([^"]+)"', pyproject)
        pyp_ver = m_pyp.group(1) if m_pyp else ""
        if pyp_ver != go_ver:
            errors.append(f"Version mismatch: version.go={go_ver!r} != pyproject.toml={pyp_ver!r}")

    py_init_path = root / "python/ruspell/__init__.py"
    if py_init_path.exists():
        py_init = py_init_path.read_text(encoding="utf-8")
        m_init = re.search(r'(?m)^__version__\s*=\s*"([^"]+)"', py_init)
        init_ver = m_init.group(1) if m_init else ""
        if init_ver != go_ver:
            errors.append(f"Version mismatch: version.go={go_ver!r} != python/ruspell/__init__.py={init_ver!r}")

    py_client_path = root / "python/ruspell/client.py"
    if py_client_path.exists():
        py_client = py_client_path.read_text(encoding="utf-8")
        m_cl = re.search(r'(?m)^PACKAGE_VERSION\s*=\s*"([^"]+)"', py_client)
        cl_ver = m_cl.group(1) if m_cl else ""
        if cl_ver != go_ver:
            errors.append(f"Version mismatch: version.go={go_ver!r} != python/ruspell/client.py={cl_ver!r}")

    conda_recipe_path = root / "packaging/conda-forge/recipe.yaml"
    if conda_recipe_path.exists():
        recipe_txt = conda_recipe_path.read_text(encoding="utf-8")
        m_rec = re.search(r'(?m)^\s*version:\s*"([^"]+)"', recipe_txt)
        rec_ver = m_rec.group(1) if m_rec else ""
        if rec_ver != go_ver:
            errors.append(f"Version mismatch: version.go={go_ver!r} != packaging/conda-forge/recipe.yaml={rec_ver!r}")

    c_hdr_path = root / "capi/libruspell.h"
    if c_hdr_path.exists():
        c_hdr = c_hdr_path.read_text(encoding="utf-8")
        m_cabi = re.search(r"(?m)^#define\s+RUSPELL_ABI_VERSION\s+(\d+)", c_hdr)
        c_abi = int(m_cabi.group(1)) if m_cabi else -1
        if c_abi != go_abi:
            errors.append(f"ABI mismatch: version.go={go_abi} != capi/libruspell.h={c_abi}")

    py_nat_path = root / "python/ruspell/_native.py"
    if py_nat_path.exists():
        py_nat = py_nat_path.read_text(encoding="utf-8")
        m_nabi = re.search(r"(?m)^EXPECTED_ABI_VERSION\s*=\s*(\d+)", py_nat)
        n_abi = int(m_nabi.group(1)) if m_nabi else -1
        if n_abi != go_abi:
            errors.append(f"ABI mismatch: version.go={go_abi} != python/ruspell/_native.py={n_abi}")

    readme = (root / "README.md").read_text(encoding="utf-8")
    if go_ver not in readme:
        errors.append(f"README.md does not mention current version {go_ver!r}")

    return go_ver, go_abi, go_schema


def check_manifest(go_ver: str, go_schema: int, require_artifacts: bool, errors: list[str], root: Path = ROOT) -> None:
    manifest_path = root / "model/manifest.json"
    if not manifest_path.exists():
        if require_artifacts:
            errors.append("model/manifest.json is REQUIRED for release / --strict mode")
        return
    try:
        manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    except Exception as exc:
        errors.append(f"model/manifest.json parse error: {exc}")
        return

    if manifest.get("schema_version") != go_schema:
        errors.append(
            f"Schema mismatch: version.go={go_schema} != model/manifest.json={manifest.get('schema_version')}"
        )

    min_ver = str(manifest.get("engine_min_version", ""))
    if not min_ver:
        errors.append("model/manifest.json missing engine_min_version")
    elif go_ver:
        try:
            if parse_semver(min_ver)[:3] > parse_semver(go_ver)[:3]:
                errors.append(f"model/manifest.json engine_min_version={min_ver} > version.go={go_ver}")
        except ValueError as exc:
            errors.append(f"model/manifest.json engine_min_version error: {exc}")

    files = manifest.get("files", {})
    counts = manifest.get("counts", {})
    hashes = manifest.get("sha256", {})
    if not files:
        errors.append("model/manifest.json has empty 'files' map")
    for key, fname in files.items():
        p = manifest_path.parent / fname
        if not p.exists():
            errors.append(f"model/manifest.json missing file for '{key}': {fname}")
            continue
        expected_hash = hashes.get(fname)
        actual_hash = sha256_file(p)
        if expected_hash != actual_hash:
            errors.append(f"model/manifest.json sha256 mismatch for {fname}: expected {expected_hash}, got {actual_hash}")
        if key not in counts:
            errors.append(f"model/manifest.json missing count for '{key}'")
        else:
            actual_cnt = count_tsv_entries(p)
            if counts[key] != actual_cnt:
                errors.append(f"model/manifest.json count mismatch for '{key}': expected {counts[key]}, got {actual_cnt}")

    # License completeness & frequency quantization checks for bundled model
    if require_artifacts:
        for lic_rel in ("THIRD_PARTY_LICENSES", "model/LICENSE"):
            if not (root / lic_rel).exists():
                errors.append(f"Missing required license/attribution file: {lic_rel}")
        prov = manifest.get("provenance") or {}
        file_lic = prov.get("file_licenses") or {}
        if not prov.get("model_data_license") or not file_lic:
            errors.append("model/manifest.json missing provenance.model_data_license or file_licenses")
        else:
            for key, fname in files.items():
                if fname not in file_lic:
                    errors.append(f"model/manifest.json missing provenance.file_licenses for {fname}")
        qspec = prov.get("quantization")
        if not isinstance(qspec, dict) or not isinstance(qspec.get("levels"), list) or not qspec["levels"]:
            errors.append("model/manifest.json missing provenance.quantization.levels")
        else:
            allowed = {int(x) for x in qspec["levels"]}
            for key, col_idx in (("unigrams", 1), ("bigrams", 2)):
                if key not in files:
                    continue
                fpath = manifest_path.parent / files[key]
                if fpath.exists():
                    opener = gzip.open if fpath.suffix == ".gz" else open
                    with opener(fpath, "rt", encoding="utf-8") as f:
                        for line in f:
                            s = line.strip()
                            if not s or s.startswith("#"):
                                continue
                            parts = s.split("\t")
                            if len(parts) <= col_idx or int(parts[col_idx]) not in allowed:
                                errors.append(f"model/{files[key]}: frequency outside declared quantization grid")
                                break


def _verify_raw_metrics(label: str, ds: dict, errors: list[str]) -> tuple[float, float, float, float]:
    """Recompute Precision/Recall/F1/Broken Rate directly from raw counters and check consistency."""
    req_ints = ("total_words", "clean_words", "gold_edits", "tp", "wrong_fix_on_typo", "fn", "broken_clean")
    for k in req_ints:
        if not isinstance(ds.get(k), int) or ds[k] < 0:
            errors.append(f"{label}: invalid or missing integer counter {k!r}")
            return 0.0, 0.0, 0.0, 100.0
    if ds["clean_words"] == 0 or ds["gold_edits"] == 0:
        errors.append(f"{label}: zero denominator (clean_words={ds['clean_words']}, gold_edits={ds['gold_edits']})")
        return 0.0, 0.0, 0.0, 100.0
    if ds["broken_clean"] > ds["clean_words"]:
        errors.append(f"{label}: broken_clean ({ds['broken_clean']}) > clean_words ({ds['clean_words']})")
    if ds["tp"] + ds["wrong_fix_on_typo"] + ds["fn"] != ds["gold_edits"]:
        errors.append(
            f"{label}: gold_edits invariant broken: tp({ds['tp']}) + wrong_fix({ds['wrong_fix_on_typo']}) + fn({ds['fn']}) != gold_edits({ds['gold_edits']})"
        )
    extra_ins = ds.get("extra_insertions", 0)
    if not isinstance(extra_ins, int) or extra_ins < 0:
        errors.append(f"{label}: invalid extra_insertions={extra_ins!r}")
        extra_ins = 0
    attempted = ds["tp"] + ds["wrong_fix_on_typo"] + ds["broken_clean"] + extra_ins
    prec = (100.0 * ds["tp"] / attempted) if attempted > 0 else 100.0
    rec = 100.0 * ds["tp"] / ds["gold_edits"]
    f1 = (2.0 * prec * rec / (prec + rec)) if (prec + rec) > 0 else 0.0
    broken = 100.0 * ds["broken_clean"] / ds["clean_words"]
    for name, calc, stored in [
        ("precision", prec, ds.get("precision")),
        ("recall", rec, ds.get("recall")),
        ("f1", f1, ds.get("f1")),
        ("broken_rate_pct", broken, ds.get("broken_rate_pct")),
    ]:
        if not isinstance(stored, (int, float)) or abs(calc - float(stored)) > 0.05:
            errors.append(f"{label}: stored {name}={stored!r} disagrees with raw counters ({calc:.3f})")
    return prec, rec, f1, broken


def check_benchmarks_sync(
    version: str, require_artifacts: bool, errors: list[str], notes: list[str], root: Path = ROOT
) -> None:
    res_path = root / "benchmarks/results.json"
    results_md = root / "benchmarks/RESULTS.md"
    if not res_path.exists():
        if require_artifacts:
            errors.append("benchmarks/results.json is REQUIRED for release / --strict mode")
        return
    if require_artifacts and not results_md.exists():
        errors.append("benchmarks/RESULTS.md is REQUIRED for release / --strict mode")

    try:
        data = json.loads(res_path.read_text(encoding="utf-8"))
    except Exception as exc:
        errors.append(f"benchmarks/results.json parse error: {exc}")
        return

    models = {m.get("key"): m for m in data.get("models", []) if isinstance(m, dict)}
    ru = models.get("ruspell_safe") or models.get("ruspell")
    if not ru:
        errors.append("benchmarks/results.json missing 'ruspell_safe' or 'ruspell' entry")
        return

    if version and not version.endswith("-dev"):
        if not str(ru.get("model", "")).startswith(f"ruspell {version} "):
            errors.append(
                f"benchmarks/results.json model label {ru.get('model')!r} does not match version {version!r}"
            )
        ru_bal = models.get("ruspell_balanced")
        if ru_bal and not str(ru_bal.get("model", "")).startswith(f"ruspell {version} "):
            errors.append(
                f"benchmarks/results.json ruspell_balanced label {ru_bal.get('model')!r} does not match version {version!r}"
            )
        env_info = data.get("environment") or {}
        if env_info.get("ruspell_version") != version:
            errors.append(
                f"benchmarks/results.json environment.ruspell_version={env_info.get('ruspell_version')!r} != {version!r}"
            )
        manifest_counts: dict[str, int] = {}
        manifest_mver: str | None = None
        manifest_path = root / "model/manifest.json"
        if manifest_path.exists():
            try:
                manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
                manifest_mver = manifest.get("model_version")
                if manifest_mver and env_info.get("model_version") != manifest_mver:
                    errors.append(
                        f"benchmarks/results.json environment.model_version={env_info.get('model_version')!r} != manifest {manifest_mver!r}"
                    )
                manifest_counts = manifest.get("counts") or {}
                if "unigrams" in manifest_counts and env_info.get("unigrams") != manifest_counts["unigrams"]:
                    errors.append(
                        f"benchmarks/results.json unigrams={env_info.get('unigrams')!r} != manifest {manifest_counts['unigrams']!r}"
                    )
                if "bigrams" in manifest_counts and env_info.get("bigrams") != manifest_counts["bigrams"]:
                    errors.append(
                        f"benchmarks/results.json bigrams={env_info.get('bigrams')!r} != manifest {manifest_counts['bigrams']!r}"
                    )
                if "unigrams" in manifest_counts and "valid_words" in manifest_counts:
                    expected_total = int(manifest_counts["unigrams"]) + int(manifest_counts["valid_words"])
                    if env_info.get("valid_words") != expected_total:
                        errors.append(
                            f"benchmarks/results.json valid_words={env_info.get('valid_words')!r} != manifest total {expected_total!r}"
                        )
            except Exception as exc:
                errors.append(f"model/manifest.json cross-check error: {exc}")
        ablation = data.get("ablation") or []
        if ablation:
            last_step = ablation[-1]
            last_lbl = str(last_step.get("label", ""))
            m_abl = re.search(rf"\bruspell\s+({SEMVER_TOKEN})", last_lbl)
            if not m_abl or m_abl.group(1) != version:
                errors.append(
                    f"benchmarks/results.json final ablation label {last_lbl!r} does not match exact version {version!r}"
                )
        supp = data.get("v040_supplementary")
        if not isinstance(supp, dict) or not supp:
            errors.append("benchmarks/results.json missing non-empty 'v040_supplementary'")
        else:
            manifest_model_ver = env_info.get("model_version")
            if supp.get("version") != version:
                errors.append(
                    f"benchmarks/results.json v040_supplementary.version={supp.get('version')!r} != {version!r}"
                )
            for block_key in ("python_batch_50k_lines", "wasm_browser_profiles"):
                blk = supp.get(block_key)
                if not isinstance(blk, dict) or not blk:
                    errors.append(f"benchmarks/results.json v040_supplementary missing {block_key!r}")
                    continue
                if blk.get("eval_version") != version:
                    errors.append(
                        f"benchmarks/results.json {block_key}.eval_version={blk.get('eval_version')!r} != {version!r}"
                    )
                if manifest_model_ver and blk.get("model_version") != manifest_model_ver:
                    errors.append(
                        f"benchmarks/results.json {block_key}.model_version={blk.get('model_version')!r} != {manifest_model_ver!r}"
                    )
            d4 = supp.get("verified_4domain_eval_summary")
            if not isinstance(d4, dict) or not d4:
                errors.append("benchmarks/results.json v040_supplementary missing 'verified_4domain_eval_summary'")
            else:
                if d4.get("eval_version") != version:
                    errors.append(
                        f"benchmarks/results.json verified_4domain_eval_summary.eval_version={d4.get('eval_version')!r} != {version!r}"
                    )
                if manifest_model_ver and d4.get("model_version") != manifest_model_ver:
                    errors.append(
                        f"benchmarks/results.json verified_4domain_eval_summary.model_version={d4.get('model_version')!r} != {manifest_model_ver!r}"
                    )
                d4_rows = d4.get("results") or []
                if not d4_rows or not str(d4_rows[0].get("model", "")).startswith(f"ruspell {version} "):
                    top_m = d4_rows[0].get("model") if d4_rows else None
                    errors.append(
                        f"benchmarks/results.json verified_4domain_eval_summary top row {top_m!r} != ruspell {version}"
                    )

    ru_ds = ru.get("ruspellru")
    md_ds = ru.get("multidomain")
    if not isinstance(ru_ds, dict) or not isinstance(md_ds, dict):
        errors.append("benchmarks/results.json missing nested 'ruspellru' or 'multidomain' dicts")
        return

    ru_p, _, ru_f1, ru_broken = _verify_raw_metrics("ruspell_safe.ruspellru", ru_ds, errors)
    md_p, _, md_f1, md_broken = _verify_raw_metrics("ruspell_safe.multidomain", md_ds, errors)

    # Zero-Harm gates computed directly from raw counters
    if ru_broken >= 0.5:
        errors.append(f"Zero-Harm gate FAILED: RUSpellRU broken_rate={ru_broken:.3f}% >= 0.50%")
    if md_broken >= 0.5:
        errors.append(f"Zero-Harm gate FAILED: MultidomainGold broken_rate={md_broken:.3f}% >= 0.50%")

    # Separate FixLayout clean gate (< 0.2% on >= 1,500 clean sentences)
    lb = data.get("layout_benchmark")
    if not isinstance(lb, dict):
        errors.append("benchmarks/results.json missing layout_benchmark")
    else:
        n_clean = lb.get("clean_sentences", 0)
        b_clean = lb.get("clean_broken_sentences", -1)
        if not isinstance(n_clean, int) or n_clean < 1500 or not isinstance(b_clean, int) or b_clean < 0:
            errors.append(f"layout_benchmark invalid clean sample: {b_clean}/{n_clean}")
        else:
            lb_pct = 100.0 * b_clean / n_clean
            if lb_pct >= 0.2:
                errors.append(f"FixLayout Zero-Harm gate FAILED: {lb_pct:.3f}% >= 0.20%")

    # Separate Full Fix (Safe) clean-text gate (< 0.50% on >= 1,500 clean sentences) from raw counters
    fc_safe = (data.get("fix_clean_benchmark") or {}).get("safe")
    if not isinstance(fc_safe, dict):
        errors.append("benchmarks/results.json missing fix_clean_benchmark.safe")
    else:
        fc_sent = fc_safe.get("sentences", 0)
        fc_words = fc_safe.get("clean_words", 0)
        fc_broken = fc_safe.get("broken_clean", -1)
        if (
            not isinstance(fc_sent, int)
            or fc_sent < 1500
            or not isinstance(fc_words, int)
            or fc_words < 1500
            or not isinstance(fc_broken, int)
            or fc_broken < 0
            or fc_broken > fc_words
        ):
            errors.append(f"fix_clean_benchmark.safe invalid raw counters: {fc_broken}/{fc_words} ({fc_sent} sent)")
        else:
            fc_pct = 100.0 * fc_broken / fc_words
            stored_fc_pct = fc_safe.get("broken_rate_pct")
            if not isinstance(stored_fc_pct, (int, float)) or abs(fc_pct - float(stored_fc_pct)) > 0.05:
                errors.append(f"fix_clean_benchmark.safe stored broken_rate_pct={stored_fc_pct!r} disagrees with {fc_pct:.3f}%")
            if fc_pct >= 0.5:
                errors.append(f"Full Fix (Safe) clean-text Zero-Harm gate FAILED: {fc_pct:.3f}% >= 0.50%")

    # Version-aware quality criteria (never silently ignore Precision < 70%)
    maj, minor = 0, 1
    if version:
        try:
            maj, minor, _, _ = parse_semver(version)
        except ValueError:
            pass
    if maj == 0 and minor <= 1:
        if ru_f1 < 42.0:
            errors.append(f"RUSpellRU F1 gate FAILED: {ru_f1:.2f}% < 42.0%")
        if md_f1 < 30.0 or md_p < 55.0:
            errors.append(f"MultidomainGold gate FAILED: F1={md_f1:.2f}% (<30) or P={md_p:.2f}% (<55)")
        if ru_p < 70.0:
            if ru_p >= 60.0:
                notes.append(
                    f"ACCEPTED WAIVER (v0.1.x unigram-only): RUSpellRU Precision={ru_p:.2f}% < 70.0% "
                    "(unigram model lacks 1->2 split segmentation, targeted for v0.2.0)"
                )
            else:
                errors.append(f"RUSpellRU Precision gate FAILED: {ru_p:.2f}% < 60.0% (floor)")
        # Performance & memory budgets from ROADMAP.md (v0.1.x)
        if float(ru.get("disk_mb", 999)) >= 5.0:
            errors.append(f"v0.1.x disk budget FAILED: {ru.get('disk_mb')} >= 5.0 MiB")
        if float(ru.get("load_rss_mb", 999)) >= 55.0:
            errors.append(f"v0.1.x steady RSS budget FAILED: {ru.get('load_rss_mb')} >= 55.0 MiB")
        if float(ru.get("peak_rss_mb", 999)) >= 110.0:
            errors.append(f"v0.1.x peak RSS budget FAILED: {ru.get('peak_rss_mb')} >= 110.0 MiB")
        if float(ru.get("words_per_sec", 0)) < 80000.0:
            errors.append(f"v0.1.x throughput budget FAILED: {ru.get('words_per_sec')} < 80000 w/s")
    else:
        # Aligned strictly with ROADMAP.md v0.2.0 criteria
        if ru_f1 < 50.0 or ru_p < 72.0:
            errors.append(f"v0.2+ RUSpellRU gate FAILED: F1={ru_f1:.2f}% (<50.0) or P={ru_p:.2f}% (<72.0)")
        if md_f1 < 42.5 or md_p < 57.0:
            errors.append(f"v0.2+ MultidomainGold gate FAILED: F1={md_f1:.2f}% (<42.5) or P={md_p:.2f}% (<57.0)")
        if float(ru.get("load_rss_mb", 999)) > 80.0:
            errors.append(f"v0.2+ steady RSS budget FAILED: {ru.get('load_rss_mb')} > 80.0 MiB")
        if float(ru.get("words_per_sec", 0)) < 30000.0:
            errors.append(f"v0.2+ throughput budget FAILED: {ru.get('words_per_sec')} < 30000 w/s")

    if results_md.exists() and version and not version.endswith("-dev"):
        # Canonical byte-for-byte check against benchmarks/compare_models.py render_results_md(data).
        # Guarantees every F1/Precision/Recall/Broken Rate/RSS/speed/counter/heading in RESULTS.md
        # matches the verified benchmarks/results.json with zero regex blind spots.
        cm = _load_python_module(root / "benchmarks/compare_models.py", "_ruspell_compare_models_check")
        if cm is None or getattr(cm, "render_results_md", None) is None:
            errors.append("benchmarks/compare_models.py (with render_results_md) is REQUIRED to verify RESULTS.md")
        else:
            expected_md = cm.render_results_md(data).encode("utf-8")
            actual_md = results_md.read_bytes()
            if actual_md != expected_md:
                errors.append(
                    "benchmarks/RESULTS.md is out of sync with benchmarks/results.json (re-run benchmarks/compare_models.py)"
                )


def _load_python_module(script: Path, mod_name: str):
    if not script.is_file():
        return None
    spec = importlib.util.spec_from_file_location(mod_name, script)
    if spec is None or spec.loader is None:
        return None
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


_HISTORY_HEADING_RE = re.compile(
    r"(?:история|было\s*(?:→|->|>)\s*стало|динамика\s+версий|предыдущие\s+версии|changelog|архив\s+версий)",
    re.IGNORECASE,
)


def _active_readme_text(readme: str) -> str:
    """Return README content excluding explicitly labeled historical/retrospective sections."""
    chunks: list[str] = []
    skip_level: int | None = None
    for line in readme.splitlines(keepends=True):
        m = re.match(r"^(#{2,6})\s+(.+?)\s*$", line)
        if m:
            lvl = len(m.group(1))
            title = m.group(2)
            if _HISTORY_HEADING_RE.search(title):
                skip_level = lvl
                continue
            if skip_level is not None and lvl <= skip_level:
                skip_level = None
        if skip_level is None:
            chunks.append(line)
    return "".join(chunks)


def _check_pyproject_urls(pyproject_path: Path, errors: list[str]) -> None:
    txt = pyproject_path.read_text(encoding="utf-8")
    urls: dict[str, str] = {}
    if tomllib is not None:
        try:
            urls = dict((tomllib.loads(txt).get("project") or {}).get("urls") or {})
        except Exception as exc:
            errors.append(f"pyproject.toml parse error: {exc}")
            return
    else:
        in_urls = False
        for line in txt.splitlines():
            s = line.strip()
            if s.startswith("["):
                in_urls = s == "[project.urls]"
                continue
            if in_urls and "=" in s:
                k, v = s.split("=", 1)
                urls[k.strip().strip('"')] = v.strip().strip('"')
    for key, expected in (
        ("Homepage", "https://rulemma.ru/"),
        ("Online Tools", "https://rulemma.ru/tools/"),
        ("HTTP API", "https://rulemma.ru/api/"),
    ):
        if urls.get(key) != expected:
            errors.append(f"pyproject.toml [project.urls].{key} = {urls.get(key)!r}, expected {expected!r}")


def _exact_prf(ds: dict) -> tuple[float, float, float, float]:
    """Compute unrounded (precision, recall, f1, broken_rate_pct) directly from raw counts."""
    if "tp" in ds and "gold_edits" in ds and "clean_words" in ds:
        tp = int(ds["tp"])
        att = tp + int(ds["wrong_fix_on_typo"]) + int(ds["broken_clean"]) + int(ds.get("extra_insertions", 0))
        ge = int(ds["gold_edits"])
        cw = int(ds["clean_words"])
        p = (100.0 * tp / att) if att > 0 else 100.0
        r = (100.0 * tp / ge) if ge > 0 else 0.0
        f1 = (2.0 * p * r / (p + r)) if (p + r) > 0 else 0.0
        brk = (100.0 * int(ds["broken_clean"]) / cw) if cw > 0 else 0.0
        return p, r, f1, brk
    return (
        float(ds.get("precision", 0.0)),
        float(ds.get("recall", 0.0)),
        float(ds.get("f1", 0.0)),
        float(ds.get("broken_rate_pct", 0.0)),
    )


def _fmt_int_space(n: int | float) -> str:
    return f"{int(round(n)):,}".replace(",", " ")


def _check_readme_benchmark_numbers(
    active_readme: str,
    version: str,
    results_data: dict,
    errors: list[str],
) -> None:
    """Verify README hero summary, main benchmark table, and ablation rows directly against raw results.json counts."""
    models_map = {
        str(m.get("key") or ""): m
        for m in results_data.get("models", [])
        if m.get("status") == "ok"
    }
    env = results_data.get("environment") or {}
    safe = models_map.get("ruspell_safe")
    if safe:
        ru_p, _, ru_f1, ru_brk = _exact_prf(safe["ruspellru"])
        _, _, mu_f1, mu_brk = _exact_prf(safe["multidomain"])
        _, _, rg_f1, _ = _exact_prf(safe["ruspellgold_subset"])
        load_rss = float(env.get("load_rss_mb", safe.get("load_rss_mb", 0.0)))
        wps_s = _fmt_int_space(safe["words_per_sec"])

        hero_m = re.search(r"<p><sub>([^<]+)</sub></p>", active_readme)
        if not hero_m:
            errors.append("README.md missing hero <p><sub>...</sub></p> metrics line")
        else:
            hero = hero_m.group(1)
            expected_hero_tokens = (
                f"{load_rss:.1f} МиБ RSS после загрузки",
                f"RUSpellRU F1 {ru_f1:.1f}% (P {ru_p:.1f}%, порча {ru_brk:.3f}%)",
                f"MultidomainGold F1 {mu_f1:.1f}% (порча {mu_brk:.3f}%)",
                f"RuSpellGold F1 {rg_f1:.1f}%",
            )
            for tok in expected_hero_tokens:
                if tok not in hero:
                    errors.append(f"README.md hero summary out of sync with results.json: missing {tok!r}")
            if not re.search(rf"{re.escape(wps_s)}\s+слов(?:а|о)?/с", hero):
                errors.append(
                    f"README.md hero summary speed out of sync with results.json: expected '{wps_s} слов*/с'"
                )

    table_spec = (
        ("ruspell_safe", f"**ruspell {version} (Safe, Go)**", "†"),
        ("ruspell_balanced", f"ruspell {version} (Balanced, Go)", "†"),
        ("hunspell_ru", "Hunspell (spylls + LibreOffice ru_RU)", ""),
        ("symspell_ru50k", "symspellpy 6.10 (ru_50k)", ""),
        ("symspell_same_dict", "symspellpy 6.10 (униграммы ruspell)", ""),
        ("autocorrect", "autocorrect 2.6.1 (ru)", ""),
        ("pyspellchecker", "pyspellchecker 0.9.1 (ru)", ""),
        ("symspell_compound", "symspellpy LookupCompound (модель ruspell)", ""),
        ("noop", "No-Op (оставить ввод)", ""),
    )
    for key, label, rss_suffix in table_spec:
        m = models_map.get(key)
        if not m:
            continue
        r1 = m["ruspellru"]
        r2 = m.get("multidomain")
        _, _, f1_1, brk_1 = _exact_prf(r1)
        if r2:
            _, _, f1_2, brk_2 = _exact_prf(r2)
            mu_f1_s = f"{f1_2:.1f}%"
            brk_s = f"{brk_1:.2f}% / {brk_2:.2f}%"
        else:
            mu_f1_s = "—"
            brk_s = f"{brk_1:.2f}% / —"
        rss_s = f"{float(m['peak_rss_mb']):.1f} МиБ{rss_suffix}"
        wps_s = "—" if key == "noop" else _fmt_int_space(m["words_per_sec"])
        reused_mark = " ‡" if m.get("reused") else ""
        expected_row = f"| {label}{reused_mark} | {f1_1:.1f}% | {mu_f1_s} | {brk_s} | {rss_s} | {wps_s} |"
        if expected_row not in active_readme:
            errors.append(
                f"README.md main benchmark row for {key!r} out of sync with results.json; expected {expected_row!r}"
            )

    ablation_labels = {
        "unigrams_only": ("1. Только униграммы (`v0.1.x` режим)", False),
        "plus_bigram_rerank": ("2. + Биграммный реранкинг опечаток", False),
        "plus_split": ("3. + Разделение склеек и дефисы (`1→2`)", False),
        "plus_merge": ("4. + Склейка разорванных слов (`2→1`, `3→1`)", False),
        "full_v020": (f"5. + Контекстная правка редких слов (полный `{version}`)", True),
    }
    for step in results_data.get("ablation") or []:
        skey = str(step.get("key") or "")
        spec = ablation_labels.get(skey)
        if not spec:
            continue
        lbl, bold = spec
        p1, r1_v, f1_1, b1 = _exact_prf(step["ruspellru"])
        p2, r2_v, f1_2, b2 = _exact_prf(step["multidomain"])
        c0 = f"**{lbl}**" if bold else lbl
        c1 = f"**{p1:.1f} / {r1_v:.1f} / {f1_1:.1f}%**" if bold else f"{p1:.1f} / {r1_v:.1f} / {f1_1:.1f}%"
        c2 = f"**{b1:.2f}%**" if bold else f"{b1:.2f}%"
        c3 = f"**{p2:.1f} / {r2_v:.1f} / {f1_2:.1f}%**" if bold else f"{p2:.1f} / {r2_v:.1f} / {f1_2:.1f}%"
        c4 = f"**{b2:.2f}%**" if bold else f"{b2:.2f}%"
        expected_ab_row = f"| {c0} | {c1} | {c2} | {c3} | {c4} |"
        if expected_ab_row not in active_readme:
            errors.append(
                f"README.md ablation row for {skey!r} out of sync with results.json; expected {expected_ab_row!r}"
            )


def check_infographics_and_public_versions(
    version: str, require_artifacts: bool, errors: list[str], root: Path = ROOT
) -> None:
    """Enforce that SVG charts, README (GitHub/PyPI), notebooks, and package metadata match current version
    and keep exact mandatory rulemma.ru ecosystem backlinks."""
    is_release = bool(version) and not version.endswith("-dev")

    # 1. Verify exact mandatory rulemma.ru backlinks across all public entry points (always enforced)
    readme_path = root / "README.md"
    readme = readme_path.read_text(encoding="utf-8") if readme_path.is_file() else ""
    for href in (
        'href="https://rulemma.ru/"',
        'href="https://rulemma.ru/tools/"',
        'href="https://rulemma.ru/api/"',
    ):
        if href not in readme:
            errors.append(f"README.md missing mandatory ecosystem backlink {href!r}")

    pyproject_path = root / "pyproject.toml"
    if pyproject_path.is_file():
        _check_pyproject_urls(pyproject_path, errors)

    doc_go_path = root / "doc.go"
    if doc_go_path.is_file():
        doc_txt = doc_go_path.read_text(encoding="utf-8")
        if not re.search(r"https://rulemma\.ru/(?![A-Za-z0-9_/-])", doc_txt):
            errors.append("doc.go missing exact root backlink 'https://rulemma.ru/'")

    recipe_path = root / "packaging/conda-forge/recipe.yaml"
    if recipe_path.is_file():
        rec_txt = recipe_path.read_text(encoding="utf-8")
        if not re.search(r"(?m)^\s*homepage:\s*https://rulemma\.ru/\s*$", rec_txt):
            errors.append("packaging/conda-forge/recipe.yaml missing exact 'homepage: https://rulemma.ru/'")

    if not is_release:
        return

    # 2. Verify fixed set of 4 Light/Dark SVG charts against benchmarks/render_charts.py using exact UTF-8 bytes
    res_path = root / "benchmarks/results.json"
    results_data = None
    if require_artifacts and res_path.is_file():
        try:
            results_data = json.loads(res_path.read_text(encoding="utf-8"))
        except Exception as exc:
            errors.append(f"benchmarks/results.json unreadable for SVG check: {exc}")
            results_data = None
        rc = _load_python_module(root / "benchmarks/render_charts.py", "_ruspell_render_charts_check")
        if rc is None:
            errors.append("benchmarks/render_charts.py is REQUIRED to verify SVG infographics")
        elif results_data is not None:
            themes = getattr(rc, "THEMES", {})
            for theme in ("light", "dark"):
                if theme not in themes:
                    errors.append(f"benchmarks/render_charts.py missing required theme {theme!r}")
                    continue
                palette = themes[theme]
                for kind, fn_name in (("benchmark", "render_benchmark"), ("pipeline", "render_pipeline")):
                    fn = getattr(rc, fn_name, None)
                    svg_rel = f"assets/{kind}-{theme}.svg"
                    svg_path = root / svg_rel
                    if not svg_path.is_file():
                        errors.append(f"Missing required SVG chart: {svg_rel}")
                        continue
                    if fn is None:
                        errors.append(f"benchmarks/render_charts.py missing function {fn_name!r}")
                        continue
                    actual_bytes = svg_path.read_bytes()
                    expected_svg = fn(theme, palette, results_data)
                    if actual_bytes != expected_svg.encode("utf-8"):
                        errors.append(
                            f"{svg_rel} is out of sync with benchmarks/results.json (re-run `make charts`)"
                        )
                    actual_svg = actual_bytes.decode("utf-8", errors="replace")
                    svg_vers = re.findall(rf"\bruspell\s+({SEMVER_TOKEN})", actual_svg)
                    if version not in svg_vers:
                        errors.append(f"{svg_rel} does not display current version 'ruspell {version}'")
                    for found_v in svg_vers:
                        if found_v != version:
                            errors.append(
                                f"{svg_rel} contains stale version 'ruspell {found_v}' (expected {version!r})"
                            )

    # 3. Verify active sections of README.md (GitHub + PyPI long description); explicit historical sections allowed
    colab_re = re.compile(
        rf"https://colab\.research\.google\.com/github/DimaKorshikov/ruspeller/blob/v({SEMVER_TOKEN})/"
    )
    if readme:
        active_readme = _active_readme_text(readme)
        if f"release-v{version}" not in active_readme:
            errors.append(f"README.md missing release badge 'release-v{version}'")
        if f'alt="Release v{version}"' not in active_readme:
            errors.append(f"README.md missing release badge alt 'alt=\"Release v{version}\"'")
        if f"| ruspell {version} |" not in active_readme:
            errors.append(f"README.md missing active comparison table header '| ruspell {version} |'")
        if f"| **ruspell {version} (Safe, Go)** |" not in active_readme:
            errors.append(f"README.md missing active benchmark row '| **ruspell {version} (Safe, Go)** |'")
        if f"| ruspell {version} (Balanced, Go) |" not in active_readme:
            errors.append(f"README.md missing active benchmark row '| ruspell {version} (Balanced, Go) |'")
        if f"(полный `{version}`)" not in active_readme:
            errors.append(f"README.md ablation table missing '(полный `{version}`)'")
        if f'alt="Бенчмарк ruspell {version} ' not in active_readme:
            errors.append(f"README.md benchmark SVG alt text does not reference 'ruspell {version}'")

        tag_url_re = re.compile(
            r"https://(?:raw\.githubusercontent\.com/DimaKorshikov/ruspeller|"
            rf"github\.com/DimaKorshikov/ruspeller/(?:blob|tree|releases/tag))/v({SEMVER_TOKEN})"
        )
        for m in tag_url_re.finditer(active_readme):
            if m.group(1) != version:
                errors.append(
                    f"README.md has stale tag URL v{m.group(1)} ({m.group(0)!r}); expected v{version}"
                )
        for m in colab_re.finditer(active_readme):
            if m.group(1) != version:
                errors.append(
                    f"README.md has stale Colab tag v{m.group(1)} ({m.group(0)!r}); expected v{version}"
                )

        stale_bench_row_re = re.compile(
            rf"\|\s*\**ruspell\s+({SEMVER_TOKEN})\s+\((?:Safe|Balanced), Go\)\**\s*\|"
        )
        for m in stale_bench_row_re.finditer(active_readme):
            if m.group(1) != version:
                errors.append(
                    f"README.md active benchmark table has stale version {m.group(1)!r} (expected {version!r})"
                )

        for m in re.finditer(rf"\(полный\s+`({SEMVER_TOKEN})`\)", active_readme):
            if m.group(1) != version:
                errors.append(
                    f"README.md ablation row has stale version {m.group(1)!r} (expected {version!r})"
                )

        for m in re.finditer(rf'alt="[^"]*(?:ruspell\s+|Release\s+v)({SEMVER_TOKEN})', active_readme):
            if m.group(1) != version:
                errors.append(
                    f"README.md image alt attribute has stale version {m.group(1)!r} (expected {version!r})"
                )

        if results_data is not None:
            _check_readme_benchmark_numbers(active_readme, version, results_data, errors)

    # 4. Verify notebooks (Colab URLs, markdown header, AND AST-verified executable RELEASE_TAG) & packaging README
    nb_dir = root / "examples/notebooks"
    if nb_dir.is_dir():
        nb_readme = nb_dir / "README.md"
        if nb_readme.is_file():
            nb_txt = nb_readme.read_text(encoding="utf-8")
            nb_vers = re.findall(rf"\bruspell\s+v({SEMVER_TOKEN})", nb_txt)
            if version not in nb_vers:
                errors.append(f"examples/notebooks/README.md does not mention exact 'ruspell v{version}'")
            for m in colab_re.finditer(nb_txt):
                if m.group(1) != version:
                    errors.append(
                        f"examples/notebooks/README.md has stale Colab tag v{m.group(1)} (expected v{version})"
                    )
        full_colab_url_re = re.compile(r"https://colab\.research\.google\.com/github/[^\s)\"'\\]+")
        for nb_file in sorted(nb_dir.glob("*.ipynb")):
            nb_txt = nb_file.read_text(encoding="utf-8")
            colab_urls = full_colab_url_re.findall(nb_txt)
            expected_colab = (
                f"https://colab.research.google.com/github/DimaKorshikov/ruspeller/"
                f"blob/v{version}/examples/notebooks/{nb_file.name}"
            )
            if expected_colab not in colab_urls:
                errors.append(f"examples/notebooks/{nb_file.name} missing exact Colab URL {expected_colab!r}")
            for curl in colab_urls:
                m_c = colab_re.match(curl)
                if not m_c or m_c.group(1) != version:
                    errors.append(
                        f"examples/notebooks/{nb_file.name} has invalid/stale Colab URL {curl!r} (expected tag v{version})"
                    )
            try:
                nb_json = json.loads(nb_txt)
                cells = nb_json.get("cells") or []
                if not cells or cells[0].get("cell_type") != "markdown":
                    errors.append(f"examples/notebooks/{nb_file.name} missing leading markdown header cell")
                else:
                    head_md = "".join(cells[0].get("source") or [])
                    h1_match = re.search(r"(?m)^#[ \t]+(.+)$", head_md)
                    if not h1_match:
                        errors.append(f"examples/notebooks/{nb_file.name} missing H1 heading in cell 0")
                    else:
                        h1_vers = re.findall(rf"\bruspell\s+v({SEMVER_TOKEN})", h1_match.group(1))
                        if version not in h1_vers or any(v != version for v in h1_vers):
                            errors.append(
                                f"examples/notebooks/{nb_file.name} H1 heading must contain exact 'ruspell v{version}'"
                            )
                    for hv in re.findall(rf"\bruspell\s+v({SEMVER_TOKEN})", head_md):
                        if hv != version:
                            errors.append(
                                f"examples/notebooks/{nb_file.name} header mentions stale version v{hv} (expected v{version})"
                            )
                found_release_tags: list[str] = []
                release_tag_defined = False
                for cell in cells:
                    if cell.get("cell_type") != "code":
                        continue
                    raw_lines = cell.get("source") or []
                    # Strip IPython shell/magic lines only for AST parsing of Python assignments
                    py_src = "".join(
                        "\n" if ln.lstrip().startswith(("!", "%")) else ln for ln in raw_lines
                    )
                    try:
                        tree = ast.parse(py_src)
                    except SyntaxError as exc:
                        errors.append(f"examples/notebooks/{nb_file.name} code cell syntax error: {exc}")
                        continue
                    for node in tree.body:
                        val_node = None
                        is_rt_assign = False
                        if isinstance(node, ast.Assign):
                            if any(isinstance(t, ast.Name) and t.id == "RELEASE_TAG" for t in node.targets):
                                is_rt_assign = True
                                val_node = node.value
                        elif isinstance(node, ast.AnnAssign):
                            if isinstance(node.target, ast.Name) and node.target.id == "RELEASE_TAG":
                                is_rt_assign = True
                                val_node = node.value
                        # Check any Load of RELEASE_TAG before it is assigned (walks entire node: Store target is ignored)
                        if not release_tag_defined and any(
                            isinstance(n, ast.Name) and n.id == "RELEASE_TAG" and isinstance(n.ctx, ast.Load)
                            for n in ast.walk(node)
                        ):
                            errors.append(
                                f"examples/notebooks/{nb_file.name} reads RELEASE_TAG before assignment"
                            )
                        if is_rt_assign:
                            if isinstance(val_node, ast.Constant) and isinstance(val_node.value, str):
                                raw_tag = val_node.value
                                found_release_tags.append(raw_tag)
                                release_tag_defined = True
                                if raw_tag != f"v{version}":
                                    errors.append(
                                        f"examples/notebooks/{nb_file.name} executable RELEASE_TAG={raw_tag!r} != 'v{version}'"
                                    )
                            else:
                                errors.append(
                                    f"examples/notebooks/{nb_file.name} RELEASE_TAG must be a literal string 'v{version}'"
                                )
                if not found_release_tags:
                    errors.append(
                        f"examples/notebooks/{nb_file.name} missing executable code assignment RELEASE_TAG = 'v{version}'"
                    )
            except Exception as exc:
                errors.append(f"examples/notebooks/{nb_file.name} JSON parse error: {exc}")

    conda_readme = root / "packaging/conda-forge/README.md"
    if conda_readme.is_file():
        cr_txt = conda_readme.read_text(encoding="utf-8")
        if not re.search(r"\(https://rulemma\.ru/\)", cr_txt):
            errors.append("packaging/conda-forge/README.md missing exact root Markdown link '(https://rulemma.ru/)'")
        for m in re.finditer(rf"https://pypi\.org/pypi/ruspell/({SEMVER_TOKEN})/json", cr_txt):
            if m.group(1) != version:
                errors.append(
                    f"packaging/conda-forge/README.md has stale PyPI JSON URL version {m.group(1)!r} (expected {version!r})"
                )

    wasm_readme = root / "cmd/ruspell-wasm/README.md"
    if wasm_readme.is_file():
        _check_wasm_readme(wasm_readme, version, results_data, errors)


def _check_wasm_readme(
    wasm_readme: Path, version: str, results_data: dict | None, errors: list[str]
) -> None:
    wr_txt = wasm_readme.read_text(encoding="utf-8")
    wr_active = _active_readme_text(wr_txt)
    wr_vers = re.findall(rf"\bv({SEMVER_TOKEN})\b", wr_active)
    if version not in wr_vers:
        errors.append(f"cmd/ruspell-wasm/README.md does not mention current version 'v{version}'")
    for found_v in wr_vers:
        if found_v != version:
            errors.append(
                f"cmd/ruspell-wasm/README.md contains stale version 'v{found_v}' (expected 'v{version}')"
            )
    supp = (results_data or {}).get("v040_supplementary") if isinstance(results_data, dict) else None
    wasm_prof = supp.get("wasm_browser_profiles") if isinstance(supp, dict) else None
    if not isinstance(wasm_prof, dict):
        return

    w_mv = wasm_prof.get("model_version")
    if isinstance(w_mv, str) and w_mv and f"`{w_mv}`" not in wr_active:
        errors.append(f"cmd/ruspell-wasm/README.md missing current WASM model_version '`{w_mv}`'")

    parsed_rows: dict[tuple[str, str], list[str]] = {}
    for line in wr_active.splitlines():
        s = line.strip()
        if not (s.startswith("|") and s.endswith("|")):
            continue
        cells = [c.strip() for c in s.strip("|").split("|")]
        if len(cells) < 8 or cells[0] == "Профиль" or set(cells[0].replace("-", "").replace(":", "")) == set():
            continue
        p_cell, ctx_cell = cells[0], cells[2]
        if "`ruspell-thin.wasm`" in p_cell:
            prof_key = "thin"
        elif "`ruspell-core.wasm` + `unigrams.tsv.gz`" in p_cell:
            prof_key = "core_unigrams"
        elif "`ruspell-core.wasm` + полная модель" in p_cell:
            prof_key = "core_full"
        else:
            continue
        if "Web Worker (1× CPU)" in ctx_cell:
            ctx_key = "web_worker_1x"
        elif "Прямой запуск (4× CPU)" in ctx_cell:
            ctx_key = "main_thread_direct_cpu_4x"
        else:
            continue
        row_id = (prof_key, ctx_key)
        if row_id in parsed_rows:
            errors.append(f"cmd/ruspell-wasm/README.md duplicate table row for {prof_key}/{ctx_key}")
        parsed_rows[row_id] = cells

    sizes = wasm_prof.get("sizes") or {}
    thin_raw = sizes.get("thin_raw_mb")
    full_kb = sizes.get("full_model_kb")
    expected_specs = (
        ("thin", "web_worker_1x"),
        ("thin", "main_thread_direct_cpu_4x"),
        ("core_unigrams", "web_worker_1x"),
        ("core_unigrams", "main_thread_direct_cpu_4x"),
        ("core_full", "web_worker_1x"),
    )
    for prof_key, ctx_key in expected_specs:
        entry = (wasm_prof.get(ctx_key) or {}).get(prof_key)
        if not isinstance(entry, dict):
            continue
        label = f"cmd/ruspell-wasm/README.md row [{prof_key} / {ctx_key}]"
        cells = parsed_rows.get((prof_key, ctx_key))
        if cells is None:
            errors.append(f"{label} is missing from browser metrics table")
            continue
        if prof_key == "thin" and isinstance(thin_raw, (int, float)):
            exp_raw = f"`{float(thin_raw):.2f} МиБ` raw"
            if exp_raw not in cells[0]:
                errors.append(f"{label} raw size cell={cells[0]!r} missing {exp_raw!r}")
        if prof_key == "core_full" and isinstance(full_kb, (int, float)):
            exp_full = f"`{float(full_kb) / 1024.0:.2f} МиБ`"
            if exp_full not in cells[0]:
                errors.append(f"{label} model size cell={cells[0]!r} missing {exp_full!r}")
        wire_kb = entry.get("wire_kb")
        if isinstance(wire_kb, (int, float)):
            if prof_key == "thin":
                exp_wire = f"`{float(wire_kb):.1f} КиБ`"
            else:
                exp_wire = f"`{float(wire_kb) / 1024.0:.2f} МиБ` (`{float(wire_kb):.1f} КиБ`)"
            if cells[1] != exp_wire:
                errors.append(f"{label} wire cell={cells[1]!r} != {exp_wire!r}")
        boot_ms = entry.get("boot_ms")
        if isinstance(boot_ms, (int, float)):
            exp_boot = f"`{float(boot_ms):.1f} мс`"
            if cells[3] != exp_boot:
                errors.append(f"{label} boot_ms cell={cells[3]!r} != {exp_boot!r}")
        load_ms = entry.get("load_model_ms")
        if isinstance(load_ms, (int, float)):
            exp_load = "`0 мс`" if float(load_ms) == 0.0 else f"`{float(load_ms) / 1000.0:.2f} с`"
            if cells[4] != exp_load:
                errors.append(f"{label} load_model_ms cell={cells[4]!r} != {exp_load!r}")
        p50_ms = entry.get("call_p50_ms")
        if isinstance(p50_ms, (int, float)):
            exp_p50 = f"`{float(p50_ms):.1f} мс`"
            if cells[5] != exp_p50:
                errors.append(f"{label} call_p50_ms cell={cells[5]!r} != {exp_p50!r}")
        mem_mb = entry.get("wasm_linear_mem_mb")
        if isinstance(mem_mb, (int, float)):
            exp_mem = f"`{float(mem_mb):.1f} МиБ`"
            if cells[6] != exp_mem:
                errors.append(f"{label} wasm_linear_mem_mb cell={cells[6]!r} != {exp_mem!r}")
        if ctx_key == "web_worker_1x":
            max_frame = entry.get("main_thread_max_frame_ms")
            if isinstance(max_frame, (int, float)):
                exp_mf = f"`{float(max_frame):.1f} мс`"
                if cells[7] != exp_mf:
                    errors.append(f"{label} max_frame cell={cells[7]!r} != {exp_mf!r}")
        elif cells[7] != "—":
            errors.append(f"{label} max_frame cell={cells[7]!r} != '—'")


def check_changelog(version: str, errors: list[str], root: Path = ROOT) -> None:
    cl = (root / "CHANGELOG.md").read_text(encoding="utf-8")
    if version.endswith("-dev"):
        if "## [Unreleased]" not in cl:
            errors.append("CHANGELOG.md missing '## [Unreleased]' section for dev version")
        return
    if not re.search(rf"(?m)^## \[{re.escape(version)}\] - \d{{4}}-\d{{2}}-\d{{2}}\s*$", cl):
        errors.append(f"CHANGELOG.md missing dated heading '## [{version}] - YYYY-MM-DD'")
    if not re.search(rf"(?m)^\[{re.escape(version)}\]:\s+https://", cl):
        errors.append(f"CHANGELOG.md missing Keep a Changelog reference link '[{version}]: https://...'")


def check_repo_hygiene(errors: list[str], root: Path = ROOT, git_dir: Path | None = None) -> None:
    git_cwd = git_dir or root
    try:
        out = subprocess.check_output(["git", "ls-files"], cwd=git_cwd, text=True)
        files = [line.strip() for line in out.splitlines() if line.strip()]
    except Exception:
        return

    forbidden_prefixes = (
        "private/",
        "raw_corpora/",
        "benchmarks/data/",
        "benchmarks/cache/",
        "bin/",
        "build/",
        "dist/",
        ".agents/",
    )
    forbidden_names = {"AGENTS.md", "CLAUDE.md", "GEMINI.md"}
    forbidden_suffixes = (".so", ".dylib", ".dll", ".pyc", ".egg-info")
    path_leak_re = re.compile(r"(/home/[a-zA-Z0-9._-]+/|/Users/[a-zA-Z0-9._-]+/|C:\\Users\\)")

    for rel in files:
        p = root / rel
        if rel.startswith(forbidden_prefixes) or p.name in forbidden_names or rel.endswith(forbidden_suffixes):
            errors.append(f"Forbidden file tracked in git: {rel}")
            continue
        if rel == "tools/release_check.py" or rel.endswith((".gz", ".png", ".jpg", ".wasm", ".bin")):
            continue
        if not p.is_file():
            continue
        try:
            text = p.read_text(encoding="utf-8")
        except UnicodeDecodeError:
            continue

        m_path = path_leak_re.search(text)
        if m_path:
            errors.append(f"Local absolute path leak in {rel}: {m_path.group(0)!r}")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Pre-release consistency & open-source hygiene check for ruspell")
    parser.add_argument(
        "--strict",
        action="store_true",
        help="Require model/manifest.json and benchmarks/results.json even on -dev versions",
    )
    parser.add_argument(
        "--root",
        type=Path,
        default=ROOT,
        help="Directory snapshot to validate (e.g. staged git index checkout)",
    )
    parser.add_argument(
        "--git-dir",
        type=Path,
        default=None,
        help="Repository root for `git ls-files` when --root points to a temporary index export",
    )
    args = parser.parse_args(argv)
    root = args.root.resolve()
    git_dir = args.git_dir.resolve() if args.git_dir else root

    errors: list[str] = []
    notes: list[str] = []
    version, abi, schema = check_versions(errors, root=root)
    require_artifacts = args.strict or (bool(version) and not version.endswith("-dev"))
    check_manifest(version, schema, require_artifacts, errors, root=root)
    check_benchmarks_sync(version, require_artifacts, errors, notes, root=root)
    check_infographics_and_public_versions(version, require_artifacts, errors, root=root)
    check_changelog(version, errors, root=root)
    check_repo_hygiene(errors, root=root, git_dir=git_dir)

    if errors:
        print(f"[release-check] FAILED ({len(errors)} issue(s)):", file=sys.stderr)
        for err in errors:
            print(f"  - {err}", file=sys.stderr)
        return 1

    mode = "strict" if require_artifacts else "dev"
    for note in notes:
        print(f"[release-check] NOTE: {note}")
    print(
        f"[release-check] OK ({mode}): version={version}, abi={abi}, model_schema={schema}, "
        "versions/manifest/licenses/quantization/benchmarks/RESULTS.md/SVGs/README/backlinks/CHANGELOG/hygiene verified"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
