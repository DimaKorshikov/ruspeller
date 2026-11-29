"""Pre-release consistency & open-source hygiene check for ruspell.

Zero external dependencies (Python stdlib only). Checks:
1. Single-source version / ABI / model schema consistency across Go, Python (when present),
   model/manifest.json (when present), README.md, and CHANGELOG.md.
2. Model manifest checksums (SHA-256) when model/manifest.json is present.
3. Synchronization of benchmarks/results.json and README.md / benchmarks/RESULTS.md (when present).
4. Keep a Changelog structure (dated release header + comparison link for non-dev versions).
5. Repository hygiene (no tracked binaries, private artifacts, or local absolute paths).
"""
from __future__ import annotations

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

    # Optional Python metadata sync (enabled once v0.3+ Python package exists)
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

    readme = (ROOT / "README.md").read_text(encoding="utf-8")
    if go_ver not in readme:
        errors.append(f"README.md does not mention current version {go_ver!r}")

    return go_ver, go_abi, go_schema


def check_manifest(go_ver: str, go_schema: int, errors: list[str]) -> None:
    manifest_path = ROOT / "model/manifest.json"
    if not manifest_path.exists():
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
    if min_ver and go_ver:
        try:
            if parse_semver(min_ver)[:3] > parse_semver(go_ver)[:3]:
                errors.append(f"model/manifest.json engine_min_version={min_ver} > version.go={go_ver}")
        except ValueError as exc:
            errors.append(f"model/manifest.json engine_min_version error: {exc}")

    files = manifest.get("files", {})
    hashes = manifest.get("sha256", {})
    for key, fname in files.items():
        p = manifest_path.parent / fname
        if not p.exists():
            errors.append(f"model/manifest.json missing file for '{key}': {fname}")
            continue
        expected = hashes.get(fname)
        actual = sha256_file(p)
        if expected != actual:
            errors.append(f"model/manifest.json sha256 mismatch for {fname}: expected {expected}, got {actual}")


def check_benchmarks_sync(version: str, errors: list[str]) -> None:
    res_path = ROOT / "benchmarks/results.json"
    if not res_path.exists():
        return
    try:
        data = json.loads(res_path.read_text(encoding="utf-8"))
    except Exception as exc:
        errors.append(f"benchmarks/results.json parse error: {exc}")
        return

    models = {m.get("key"): m for m in data.get("models", []) if isinstance(m, dict)}
    ru = models.get("ruspell")
    if ru and version and not version.endswith("-dev"):
        if version not in str(ru.get("model", "")):
            errors.append(
                f"benchmarks/results.json model label {ru.get('model')!r} does not match version {version!r}"
            )
        broken = ru.get("broken_rate_pct")
        if isinstance(broken, (int, float)) and broken >= 0.5:
            errors.append(f"Zero-Harm gate FAILED: broken_rate_pct={broken:.2f}% >= 0.50%")

    results_md = ROOT / "benchmarks/RESULTS.md"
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
    errors: list[str] = []
    version, abi, schema = check_versions(errors)
    check_manifest(version, schema, errors)
    check_benchmarks_sync(version, errors)
    check_changelog(version, errors)
    check_repo_hygiene(errors)

    if errors:
        print(f"[release-check] FAILED ({len(errors)} issue(s)):", file=sys.stderr)
        for err in errors:
            print(f"  - {err}", file=sys.stderr)
        return 1

    print(
        f"[release-check] OK: version={version}, abi={abi}, model_schema={schema}, "
        "versions/manifest/CHANGELOG/hygiene verified"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
