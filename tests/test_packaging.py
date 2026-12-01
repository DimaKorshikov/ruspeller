"""Packaging, MANIFEST.in, SPDX metadata, and sdist -> wheel integration tests."""
from __future__ import annotations

import os
import platform
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def _find_go() -> str | None:
    env_go = os.environ.get("GO")
    if env_go and Path(env_go).is_file():
        return env_go
    found = shutil.which("go")
    if found:
        return found
    local_go = Path.home() / ".local" / "bin" / "go"
    return str(local_go) if local_go.is_file() else None


def _setuptools_major() -> int:
    try:
        import setuptools

        return int(setuptools.__version__.split(".", 1)[0])
    except Exception:
        return 0


class TestPackagingContract(unittest.TestCase):
    def test_pyproject_spdx_and_setup_hardening(self) -> None:
        pyproject = (ROOT / "pyproject.toml").read_text(encoding="utf-8")
        self.assertIn('license = "MIT AND BSD-3-Clause AND CC-BY-SA-3.0 AND Unicode-3.0"', pyproject)
        self.assertIn('license-files = ["LICENSE", "THIRD_PARTY_LICENSES", "model/LICENSE"]', pyproject)
        third_party = (ROOT / "THIRD_PARTY_LICENSES").read_text(encoding="utf-8")
        self.assertIn("Copyright (c) 2009 The Go Authors.", third_party)
        self.assertIn("Redistribution and use in source and binary forms", third_party)

        setup_py = (ROOT / "setup.py").read_text(encoding="utf-8")
        self.assertIn('"-trimpath"', setup_py)
        self.assertIn('"-buildvcs=false"', setup_py)
        self.assertIn("Missing required ruspell model files", setup_py)
        self.assertIn("Cannot build ruspell native library", setup_py)

        manifest_in = (ROOT / "MANIFEST.in").read_text(encoding="utf-8")
        for required in (
            "include go.mod",
            "include *.go",
            "include capi/capi.go",
            "include capi/libruspell.h",
            "include model/manifest.json",
            "include model/LICENSE",
            "include model/*.gz",
            "recursive-include python/ruspell *.py",
        ):
            self.assertIn(required, manifest_in)

    @unittest.skipIf(_setuptools_major() < 77, "requires setuptools>=77 for PEP 639 build_meta")
    def test_sdist_to_wheel_negative_guards_and_clean_import(self) -> None:
        go_bin = _find_go()
        if not go_bin:
            self.skipTest("Go compiler not found")

        with tempfile.TemporaryDirectory(prefix="ruspell-pkg-") as td:
            td_path = Path(td)
            dist_dir = td_path / "dist"
            dist_dir.mkdir()

            # 1. Build sdist in an isolated copy of repo root (avoid polluting checkout with egg-info)
            sdist_out = subprocess.run(
                [
                    sys.executable,
                    "-c",
                    f"from setuptools import build_meta; print(build_meta.build_sdist({str(dist_dir)!r}))",
                ],
                cwd=ROOT,
                capture_output=True,
                text=True,
                check=True,
            )
            sdist_name = sdist_out.stdout.strip().splitlines()[-1]
            sdist_path = dist_dir / sdist_name
            self.assertTrue(sdist_path.is_file())

            # Clean egg-info if setuptools created it in python/
            egg_info = ROOT / "python" / "ruspell.egg-info"
            if egg_info.exists():
                shutil.rmtree(egg_info)

            extract_dir = td_path / "extracted"
            extract_dir.mkdir()
            with tarfile.open(sdist_path, "r:gz") as tf:
                tf.extractall(extract_dir, filter="data")
            src_dirs = [p for p in extract_dir.iterdir() if p.is_dir()]
            self.assertEqual(len(src_dirs), 1)
            src_dir = src_dirs[0]

            # 2. Negative guard A: missing Go & no prebuilt shared lib MUST fail
            no_go = subprocess.run(
                [
                    sys.executable,
                    "-c",
                    f"from setuptools import build_meta; build_meta.build_wheel({str(td_path / 'fail_nogo')!r})",
                ],
                cwd=src_dir,
                env={"PATH": "/nonexistent", "HOME": "/nonexistent"},
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(no_go.returncode, 0)
            self.assertIn("Cannot build ruspell native library", no_go.stderr + no_go.stdout)

            # 3. Negative guard B: missing required model file MUST fail
            no_model_dir = td_path / "src_no_model"
            shutil.copytree(src_dir, no_model_dir)
            (no_model_dir / "model" / "bigrams.tsv.gz").unlink()
            no_model = subprocess.run(
                [
                    sys.executable,
                    "-c",
                    f"from setuptools import build_meta; build_meta.build_wheel({str(td_path / 'fail_nomodel')!r})",
                ],
                cwd=no_model_dir,
                env={**os.environ, "GO": go_bin},
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(no_model.returncode, 0)
            self.assertIn("Missing required ruspell model files", no_model.stderr + no_model.stdout)

            # 4. Positive build: sdist -> platform wheel
            whl_out = subprocess.run(
                [
                    sys.executable,
                    "-c",
                    f"from setuptools import build_meta; print(build_meta.build_wheel({str(dist_dir)!r}))",
                ],
                cwd=src_dir,
                env={**os.environ, "GO": go_bin},
                capture_output=True,
                text=True,
                check=True,
            )
            whl_name = whl_out.stdout.strip().splitlines()[-1]
            whl_path = dist_dir / whl_name
            self.assertTrue(whl_path.is_file())
            self.assertNotIn("-any.whl", whl_name)

            # 5. Inspect wheel contents, SPDX expression, and native binary hygiene
            with zipfile.ZipFile(whl_path) as zf:
                names = zf.namelist()
                meta_name = next(n for n in names if n.endswith(".dist-info/METADATA"))
                meta = zf.read(meta_name).decode("utf-8")
                self.assertIn("License-Expression: MIT AND BSD-3-Clause AND CC-BY-SA-3.0 AND Unicode-3.0", meta)
                tp_name = next(n for n in names if n.endswith(".dist-info/licenses/THIRD_PARTY_LICENSES"))
                tp_text = zf.read(tp_name).decode("utf-8")
                self.assertIn("Copyright (c) 2009 The Go Authors.", tp_text)
                self.assertIn("Redistribution and use in source and binary forms", tp_text)

                model_entries = sorted(n for n in names if n.startswith("ruspell/model/"))
                self.assertEqual(
                    model_entries,
                    [
                        "ruspell/model/LICENSE",
                        "ruspell/model/bigrams.tsv.gz",
                        "ruspell/model/manifest.json",
                        "ruspell/model/unigrams.tsv.gz",
                        "ruspell/model/valid_words.fc.gz",
                    ],
                )
                lib_entry = next(
                    n for n in names if n.startswith("ruspell/") and n.endswith((".so", ".dylib", ".dll"))
                )
                lib_bytes = zf.read(lib_entry)
                self.assertNotIn(b"/home/", lib_bytes)
                self.assertNotIn(str(td_path).encode("utf-8"), lib_bytes)

                if platform.system() == "Linux" and shutil.which("nm"):
                    tmp_so = td_path / "wheel_lib.so"
                    tmp_so.write_bytes(lib_bytes)
                    nm_out = subprocess.check_output(
                        ["nm", "-D", "--defined-only", str(tmp_so)], text=True
                    )
                    syms = {ln.split()[-1] for ln in nm_out.splitlines() if ln.strip()}
                    self.assertNotIn("main", syms)
                    self.assertIn("ruspell_with_options", syms)

            # 6. Extract wheel to isolated site dir outside checkout and import from /tmp
            site_dir = td_path / "site"
            with zipfile.ZipFile(whl_path) as zf:
                zf.extractall(site_dir)
            smoke = subprocess.run(
                [
                    sys.executable,
                    "-I",
                    "-c",
                    (
                        f"import sys; sys.path.insert(0, {str(site_dir)!r}); "
                        "import ruspell; "
                        "sp = ruspell.RuSpell(min_version='0.3.0', strict_version=True); "
                        "assert sp.fix('ghbdtn, купитьтелефон и лампа 60 ват') == 'привет, купить телефон и лампа 60 ватт'; "
                        "sp.close()"
                    ),
                ],
                cwd=tempfile.gettempdir(),
                capture_output=True,
                text=True,
                check=True,
            )
            self.assertEqual(smoke.returncode, 0)


if __name__ == "__main__":
    unittest.main()
