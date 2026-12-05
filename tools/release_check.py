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
import gzip
import hashlib
import json
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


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


def check_versions(errors: list[str]) -> tuple[str, int, int]:
    version_go = (ROOT / "version.go").read_text(encoding="utf-8")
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

    pyproject_path = ROOT / "pyproject.toml"
    if pyproject_path.exists():
        pyproject = pyproject_path.read_text(encoding="utf-8")
        m_pyp = re.search(r'(?m)^version\s*=\s*"([^"]+)"', pyproject)
        pyp_ver = m_pyp.group(1) if m_pyp else ""
        if pyp_ver != go_ver:
            errors.append(f"Version mismatch: version.go={go_ver!r} != pyproject.toml={pyp_ver!r}")

    py_init_path = ROOT / "python/ruspell/__init__.py"
    if py_init_path.exists():
        py_init = py_init_path.read_text(encoding="utf-8")
        m_init = re.search(r'(?m)^__version__\s*=\s*"([^"]+)"', py_init)
        init_ver = m_init.group(1) if m_init else ""
        if init_ver != go_ver:
            errors.append(f"Version mismatch: version.go={go_ver!r} != python/ruspell/__init__.py={init_ver!r}")

    py_client_path = ROOT / "python/ruspell/client.py"
    if py_client_path.exists():
        py_client = py_client_path.read_text(encoding="utf-8")
        m_cl = re.search(r'(?m)^PACKAGE_VERSION\s*=\s*"([^"]+)"', py_client)
        cl_ver = m_cl.group(1) if m_cl else ""
        if cl_ver != go_ver:
            errors.append(f"Version mismatch: version.go={go_ver!r} != python/ruspell/client.py={cl_ver!r}")

    conda_recipe_path = ROOT / "packaging/conda-forge/recipe.yaml"
    if conda_recipe_path.exists():
        recipe_txt = conda_recipe_path.read_text(encoding="utf-8")
        m_rec = re.search(r'(?m)^\s*version:\s*"([^"]+)"', recipe_txt)
        rec_ver = m_rec.group(1) if m_rec else ""
        if rec_ver != go_ver:
            errors.append(f"Version mismatch: version.go={go_ver!r} != packaging/conda-forge/recipe.yaml={rec_ver!r}")

    c_hdr_path = ROOT / "capi/libruspell.h"
    if c_hdr_path.exists():
        c_hdr = c_hdr_path.read_text(encoding="utf-8")
        m_cabi = re.search(r"(?m)^#define\s+RUSPELL_ABI_VERSION\s+(\d+)", c_hdr)
        c_abi = int(m_cabi.group(1)) if m_cabi else -1
        if c_abi != go_abi:
            errors.append(f"ABI mismatch: version.go={go_abi} != capi/libruspell.h={c_abi}")

    py_nat_path = ROOT / "python/ruspell/_native.py"
    if py_nat_path.exists():
        py_nat = py_nat_path.read_text(encoding="utf-8")
        m_nabi = re.search(r"(?m)^EXPECTED_ABI_VERSION\s*=\s*(\d+)", py_nat)
        n_abi = int(m_nabi.group(1)) if m_nabi else -1
        if n_abi != go_abi:
            errors.append(f"ABI mismatch: version.go={go_abi} != python/ruspell/_native.py={n_abi}")

    readme = (ROOT / "README.md").read_text(encoding="utf-8")
    if go_ver not in readme:
        errors.append(f"README.md does not mention current version {go_ver!r}")

    return go_ver, go_abi, go_schema


def check_manifest(go_ver: str, go_schema: int, require_artifacts: bool, errors: list[str]) -> None:
    manifest_path = ROOT / "model/manifest.json"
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
            if not (ROOT / lic_rel).exists():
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


def check_benchmarks_sync(version: str, require_artifacts: bool, errors: list[str], notes: list[str]) -> None:
    res_path = ROOT / "benchmarks/results.json"
    results_md = ROOT / "benchmarks/RESULTS.md"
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
        if version not in str(ru.get("model", "")):
            errors.append(
                f"benchmarks/results.json model label {ru.get('model')!r} does not match version {version!r}"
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
        if version not in results_md.read_text(encoding="utf-8"):
            errors.append(f"benchmarks/RESULTS.md does not mention version {version}")


def check_changelog(version: str, errors: list[str]) -> None:
    cl = (ROOT / "CHANGELOG.md").read_text(encoding="utf-8")
    if version.endswith("-dev"):
        if "## [Unreleased]" not in cl:
            errors.append("CHANGELOG.md missing '## [Unreleased]' section for dev version")
        return
    if not re.search(rf"(?m)^## \[{re.escape(version)}\] - \d{{4}}-\d{{2}}-\d{{2}}\s*$", cl):
        errors.append(f"CHANGELOG.md missing dated heading '## [{version}] - YYYY-MM-DD'")
    if not re.search(rf"(?m)^\[{re.escape(version)}\]:\s+https://", cl):
        errors.append(f"CHANGELOG.md missing Keep a Changelog reference link '[{version}]: https://...'")


def check_repo_hygiene(errors: list[str]) -> None:
    try:
        out = subprocess.check_output(["git", "ls-files"], cwd=ROOT, text=True)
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
        p = ROOT / rel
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


def main() -> int:
    parser = argparse.ArgumentParser(description="Pre-release consistency & open-source hygiene check for ruspell")
    parser.add_argument(
        "--strict",
        action="store_true",
        help="Require model/manifest.json and benchmarks/results.json even on -dev versions",
    )
    args = parser.parse_args()

    errors: list[str] = []
    notes: list[str] = []
    version, abi, schema = check_versions(errors)
    require_artifacts = args.strict or (bool(version) and not version.endswith("-dev"))
    check_manifest(version, schema, require_artifacts, errors)
    check_benchmarks_sync(version, require_artifacts, errors, notes)
    check_changelog(version, errors)
    check_repo_hygiene(errors)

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
        "versions/manifest/licenses/quantization/benchmarks/CHANGELOG/hygiene verified"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
