"""Packaging, MANIFEST.in, SPDX metadata, and sdist -> wheel integration tests."""
from __future__ import annotations

import os
import platform
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest
import zipfile
from pathlib import Path

try:
    import tomllib  # type: ignore[import-not-found]
except ImportError:
    tomllib = None  # type: ignore[assignment]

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

            # 3b. Negative guard C: cross-OS RUSPELL_PLAT_NAME without matching prebuilt library MUST fail
            wrong_plat_env = {**os.environ, "GO": go_bin}
            if platform.system() == "Windows":
                wrong_plat_env["RUSPELL_PLAT_NAME"] = "manylinux_2_28_x86_64"
            else:
                wrong_plat_env["RUSPELL_PLAT_NAME"] = "win_amd64"
            wrong_plat = subprocess.run(
                [
                    sys.executable,
                    "-c",
                    f"from setuptools import build_meta; build_meta.build_wheel({str(td_path / 'fail_wrong_plat')!r})",
                ],
                cwd=src_dir,
                env=wrong_plat_env,
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(wrong_plat.returncode, 0)
            self.assertIn("differs from host", wrong_plat.stderr + wrong_plat.stdout)

            # 3c. Negative guard D: RUSPELL_PREBUILT_LIB with wrong binary format/extension MUST fail
            fake_dll = td_path / "not_a_dll.so"
            fake_dll.write_bytes(b"\x7fELF" + b"\x00" * 32)
            bad_prebuilt = subprocess.run(
                [
                    sys.executable,
                    "-c",
                    f"from setuptools import build_meta; build_meta.build_wheel({str(td_path / 'fail_bad_prebuilt')!r})",
                ],
                cwd=src_dir,
                env={
                    **os.environ,
                    "GO": go_bin,
                    "RUSPELL_PLAT_NAME": "win_amd64",
                    "RUSPELL_PREBUILT_LIB": str(fake_dll),
                },
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(bad_prebuilt.returncode, 0)
            self.assertIn("not a valid Windows PE .dll", bad_prebuilt.stderr + bad_prebuilt.stdout)

            # 3d. Negative guard E: same OS, DIFFERENT architecture without RUSPELL_PREBUILT_LIB MUST fail
            host_os = platform.system()
            host_mach = platform.machine().lower()
            is_arm = host_mach in ("arm64", "aarch64")
            if host_os == "Linux":
                same_os_other_arch = "manylinux_2_28_x86_64" if is_arm else "manylinux_2_28_aarch64"
            elif host_os == "Darwin":
                same_os_other_arch = "macosx_11_0_x86_64" if is_arm else "macosx_11_0_arm64"
            else:
                same_os_other_arch = "win_amd64" if is_arm else "win_arm64"
            wrong_arch_native = subprocess.run(
                [
                    sys.executable,
                    "-c",
                    f"from setuptools import build_meta; build_meta.build_wheel({str(td_path / 'fail_wrong_arch_native')!r})",
                ],
                cwd=src_dir,
                env={**os.environ, "GO": go_bin, "RUSPELL_PLAT_NAME": same_os_other_arch},
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(wrong_arch_native.returncode, 0)
            self.assertIn("differs from host", wrong_arch_native.stderr + wrong_arch_native.stdout)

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

            # 4b. Negative guard F: real host-arch binary paired with SAME-OS DIFFERENT-ARCH tag MUST fail
            with zipfile.ZipFile(whl_path) as zf:
                built_lib_entry = next(
                    n for n in zf.namelist() if n.startswith("ruspell/") and n.endswith((".so", ".dylib", ".dll"))
                )
                real_lib_path = td_path / Path(built_lib_entry).name
                real_lib_path.write_bytes(zf.read(built_lib_entry))

            wrong_arch_prebuilt = subprocess.run(
                [
                    sys.executable,
                    "-c",
                    f"from setuptools import build_meta; build_meta.build_wheel({str(td_path / 'fail_wrong_arch_prebuilt')!r})",
                ],
                cwd=src_dir,
                env={
                    **os.environ,
                    "GO": go_bin,
                    "RUSPELL_PLAT_NAME": same_os_other_arch,
                    "RUSPELL_PREBUILT_LIB": str(real_lib_path),
                },
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(wrong_arch_prebuilt.returncode, 0)
            self.assertIn("architecture mismatch", wrong_arch_prebuilt.stderr + wrong_arch_prebuilt.stdout)

            # 4c. Negative guard G: bdist_wheel --plat-name override with same-OS different arch MUST fail
            wrong_cli_plat = subprocess.run(
                [
                    sys.executable,
                    "setup.py",
                    "bdist_wheel",
                    "--plat-name",
                    same_os_other_arch,
                    "--dist-dir",
                    str(td_path / "fail_cli_plat"),
                ],
                cwd=src_dir,
                env={**os.environ, "GO": go_bin},
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(wrong_cli_plat.returncode, 0)
            self.assertIn("architecture mismatch", wrong_cli_plat.stderr + wrong_cli_plat.stdout)

            # 4d. Negative guards H & I: compressed PEP 425 tag mixing x86_64 + aarch64 MUST fail
            if host_os == "Linux":
                mixed_arch_tag = "manylinux_2_28_x86_64.manylinux_2_28_aarch64"
                compat_multi_tag = (
                    "manylinux_2_17_aarch64.manylinux2014_aarch64"
                    if is_arm
                    else "manylinux_2_17_x86_64.manylinux2014_x86_64"
                )
            elif host_os == "Darwin":
                mixed_arch_tag = "macosx_11_0_x86_64.macosx_11_0_arm64"
                compat_multi_tag = (
                    "macosx_11_0_arm64.macosx_12_0_arm64"
                    if is_arm
                    else "macosx_11_0_x86_64.macosx_12_0_x86_64"
                )
            else:
                mixed_arch_tag = "win_amd64.win_arm64"
                compat_multi_tag = None

            mixed_prebuilt = subprocess.run(
                [
                    sys.executable,
                    "-c",
                    f"from setuptools import build_meta; build_meta.build_wheel({str(td_path / 'fail_mixed_prebuilt')!r})",
                ],
                cwd=src_dir,
                env={
                    **os.environ,
                    "GO": go_bin,
                    "RUSPELL_PLAT_NAME": mixed_arch_tag,
                    "RUSPELL_PREBUILT_LIB": str(real_lib_path),
                },
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(mixed_prebuilt.returncode, 0)
            self.assertIn("architecture mismatch", mixed_prebuilt.stderr + mixed_prebuilt.stdout)

            mixed_native = subprocess.run(
                [
                    sys.executable,
                    "-c",
                    f"from setuptools import build_meta; build_meta.build_wheel({str(td_path / 'fail_mixed_native')!r})",
                ],
                cwd=src_dir,
                env={**os.environ, "GO": go_bin, "RUSPELL_PLAT_NAME": mixed_arch_tag},
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(mixed_native.returncode, 0)
            self.assertIn("differs from host", mixed_native.stderr + mixed_native.stdout)

            # 4e. Positive guard J: compressed PEP 425 tag with two compatible aliases of the SAME arch MUST pass
            if compat_multi_tag:
                compat_dist = td_path / "compat_multi_dist"
                compat_dist.mkdir()
                compat_out = subprocess.run(
                    [
                        sys.executable,
                        "-c",
                        f"from setuptools import build_meta; print(build_meta.build_wheel({str(compat_dist)!r}))",
                    ],
                    cwd=src_dir,
                    env={
                        **os.environ,
                        "GO": go_bin,
                        "RUSPELL_PLAT_NAME": compat_multi_tag,
                        "RUSPELL_PREBUILT_LIB": str(real_lib_path),
                    },
                    capture_output=True,
                    text=True,
                    check=True,
                )
                compat_whl = compat_out.stdout.strip().splitlines()[-1]
                self.assertIn(f"-py3-none-{compat_multi_tag}.whl", compat_whl)
                self.assertTrue((compat_dist / compat_whl).is_file())

                # 4f. CLI --plat-name compressed tag guards (both arch orders, mixed OS, whitespace, compatible pair)
                rev_mixed_tag = ".".join(reversed(mixed_arch_tag.split(".")))
                mixed_os_tag = (
                    f"{compat_multi_tag.split('.')[0]}.win_amd64"
                    if host_os != "Windows"
                    else "win_amd64.manylinux_2_28_x86_64"
                )
                ws_tag = ". ".join(compat_multi_tag.split("."))
                for bad_cli_tag, expected_err in (
                    (mixed_arch_tag, "architecture mismatch"),
                    (rev_mixed_tag, "architecture mismatch"),
                    (mixed_os_tag, "mixes multiple operating systems"),
                    (ws_tag, "whitespace"),
                ):
                    cli_fail = subprocess.run(
                        [
                            sys.executable,
                            "setup.py",
                            "bdist_wheel",
                            "--plat-name",
                            bad_cli_tag,
                            "--dist-dir",
                            str(td_path / "fail_cli_multi"),
                        ],
                        cwd=src_dir,
                        env={**os.environ, "GO": go_bin},
                        capture_output=True,
                        text=True,
                    )
                    self.assertNotEqual(cli_fail.returncode, 0, f"expected CLI failure for {bad_cli_tag}")
                    self.assertIn(expected_err, (cli_fail.stderr + cli_fail.stdout).lower())

                # Whitespace in RUSPELL_PLAT_NAME MUST be rejected (not stripped into valid tag)
                ws_fail = subprocess.run(
                    [
                        sys.executable,
                        "-c",
                        f"from setuptools import build_meta; build_meta.build_wheel({str(td_path / 'fail_ws')!r})",
                    ],
                    cwd=src_dir,
                    env={
                        **os.environ,
                        "GO": go_bin,
                        "RUSPELL_PLAT_NAME": ws_tag,
                        "RUSPELL_PREBUILT_LIB": str(real_lib_path),
                    },
                    capture_output=True,
                    text=True,
                )
                self.assertNotEqual(ws_fail.returncode, 0)
                self.assertIn("whitespace", (ws_fail.stderr + ws_fail.stdout).lower())

                # Compatible compressed tag via CLI --plat-name MUST preserve '.' and emit both WHEEL Tag entries
                cli_ok_dir = td_path / "cli_compat_multi_dist"
                cli_ok_dir.mkdir()
                subprocess.run(
                    [
                        sys.executable,
                        "setup.py",
                        "bdist_wheel",
                        "--plat-name",
                        compat_multi_tag,
                        "--dist-dir",
                        str(cli_ok_dir),
                    ],
                    cwd=src_dir,
                    env={**os.environ, "GO": go_bin},
                    capture_output=True,
                    text=True,
                    check=True,
                )
                cli_wheels = list(cli_ok_dir.glob("*.whl"))
                self.assertEqual(len(cli_wheels), 1)
                self.assertIn(f"-py3-none-{compat_multi_tag}.whl", cli_wheels[0].name)
                with zipfile.ZipFile(cli_wheels[0]) as czf:
                    wheel_meta_name = next(n for n in czf.namelist() if n.endswith(".dist-info/WHEEL"))
                    wheel_meta = czf.read(wheel_meta_name).decode("utf-8")
                    for part in compat_multi_tag.split("."):
                        self.assertIn(f"Tag: py3-none-{part}", wheel_meta)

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

    def test_release_pypi_workflow_and_readme_urls(self) -> None:
        wf_path = ROOT / ".github" / "workflows" / "release-pypi.yml"
        self.assertTrue(wf_path.is_file(), "missing .github/workflows/release-pypi.yml")
        wf_text = wf_path.read_text(encoding="utf-8")
        for token in (
            "pypa/gh-action-pypi-publish@release/v1",
            "manylinux_2_28_",
            "auditwheel repair",
            "macosx_11_0_arm64",
            "macosx_11_0_x86_64",
            "wheel-macosx_11_0_x86_64",
            "wheel-win-amd64",
            "objdump -p",
            "twine check --strict",
            "sha256sum -c -",
            "ruspell-sdist",
            "vtool",
            "Assert-LastExitCode",
            "$PSNativeCommandUseErrorActionPreference = $true",
        ):
            self.assertIn(token, wf_text, f"release-pypi.yml missing {token!r}")
        self.assertNotIn("macosx_10_15_x86_64", wf_text, "Go 1.23 requires macOS 11.0+, must not tag 10_15")

        pyproject = (ROOT / "pyproject.toml").read_text(encoding="utf-8")
        self.assertIn('content-type = "text/markdown"', pyproject)
        self.assertIn('Homepage = "https://rulemma.ru/"', pyproject)
        self.assertIn("https://rulemma.ru/tools/", pyproject)
        self.assertIn("https://rulemma.ru/api/", pyproject)

        readme = (ROOT / "README.md").read_text(encoding="utf-8")
        self.assertNotIn('src="assets/', readme, "README.md must use absolute URLs for PyPI rendering")
        self.assertNotIn('srcset="assets/', readme, "README.md must use absolute URLs for PyPI rendering")
        self.assertNotIn("macosx_10_15_x86_64", readme)
        self.assertIn('href="https://rulemma.ru/"', readme)
        self.assertIn('href="https://rulemma.ru/tools/"', readme)
        self.assertIn('href="https://rulemma.ru/api/"', readme)

        doc_go = (ROOT / "doc.go").read_text(encoding="utf-8")
        self.assertIn("https://rulemma.ru/", doc_go)

        recipe_path = ROOT / "packaging" / "conda-forge" / "recipe.yaml"
        self.assertTrue(recipe_path.is_file(), "missing packaging/conda-forge/recipe.yaml")
        recipe = recipe_path.read_text(encoding="utf-8")
        for token in (
            "schema_version: 1",
            "name: ruspell",
            "homepage: https://rulemma.ru/",
            "compiler('go-cgo')",
            "compiler('m2w64_c')",
            "license: MIT AND BSD-3-Clause AND CC-BY-SA-3.0 AND Unicode-3.0",
            "- THIRD_PARTY_LICENSES",
            "- model/LICENSE",
        ):
            self.assertIn(token, recipe, f"conda-forge recipe.yaml missing {token!r}")

    def test_release_pypi_workflow_structure_and_guards(self) -> None:
        """Structural YAML audit of OIDC least-privilege permissions, tag/event matrix, and 6-artifact validator."""
        try:
            import yaml  # type: ignore
        except ImportError:
            self.skipTest("requires PyYAML for structural workflow verification")

        wf_path = ROOT / ".github" / "workflows" / "release-pypi.yml"
        wf = yaml.safe_load(wf_path.read_text(encoding="utf-8"))
        self.assertIsInstance(wf, dict)
        # 1. Top-level permissions MUST be read-only (never grant id-token globally)
        self.assertEqual(wf.get("permissions"), {"contents": "read"})
        jobs = wf["jobs"]
        self.assertEqual(
            set(jobs.keys()),
            {
                "build-sdist",
                "build-linux-wheels",
                "build-macos-wheels",
                "build-windows-wheel",
                "verify-wheels",
                "publish-testpypi",
                "publish-pypi",
            },
        )
        for jname, jdef in jobs.items():
            if jname in ("publish-testpypi", "publish-pypi"):
                self.assertEqual(jdef.get("permissions"), {"id-token": "write"}, jname)
                self.assertEqual(set(jdef.get("needs", [])), {"build-sdist", "verify-wheels"}, jname)
            else:
                self.assertNotIn("permissions", jdef, f"non-publish job {jname} must not elevate permissions")

        self.assertEqual(jobs["publish-testpypi"]["environment"]["name"], "testpypi")
        self.assertEqual(jobs["publish-pypi"]["environment"]["name"], "pypi")
        self.assertIn("version", jobs["build-sdist"].get("outputs", {}))

        # Verify macOS matrix targets 11.0 for both arm64 and x86_64
        mac_entries = jobs["build-macos-wheels"]["strategy"]["matrix"]["include"]
        self.assertEqual({e["plat"] for e in mac_entries}, {"macosx_11_0_arm64", "macosx_11_0_x86_64"})
        self.assertTrue(all(e["deploy_target"] == "11.0" for e in mac_entries))

        # 2. Execute the exact embedded tag-guard script from build-sdist across event matrix
        ver_step = next(s for s in jobs["build-sdist"]["steps"] if s.get("id") == "version_check")
        tag_guard_src = ver_step["run"].split("python3 - <<'EOF'\n", 1)[1].split("\nEOF", 1)[0]
        pyproject_text = (ROOT / "pyproject.toml").read_text(encoding="utf-8")
        if tomllib is not None:
            pkg_ver = tomllib.loads(pyproject_text)["project"]["version"]
        else:
            m_ver = re.search(r'^version\s*=\s*"([^"]+)"', pyproject_text, re.MULTILINE)
            assert m_ver is not None
            pkg_ver = m_ver.group(1)
        event_cases = [
            # (event_name, ref_type, ref_name, target, should_pass)
            ("push", "tag", f"v{pkg_ver}", "", True),
            ("push", "tag", "v9.9.9", "", False),
            ("push", "branch", "main", "", False),
            ("workflow_dispatch", "branch", "main", "testpypi", True),
            ("workflow_dispatch", "branch", "main", "dry-run", True),
            ("workflow_dispatch", "branch", "main", "pypi", False),
            ("workflow_dispatch", "tag", "v9.9.9", "pypi", False),
            ("workflow_dispatch", "tag", f"v{pkg_ver}", "pypi", True),
        ]
        for ev, rtype, rname, target, should_pass in event_cases:
            res = subprocess.run(
                [sys.executable, "-c", tag_guard_src],
                cwd=ROOT,
                env={
                    **os.environ,
                    "EVENT_NAME": ev,
                    "REF_TYPE": rtype,
                    "REF_NAME": rname,
                    "TARGET": target,
                },
                capture_output=True,
                text=True,
            )
            if should_pass:
                self.assertEqual(res.returncode, 0, f"case {(ev, rtype, rname, target)} failed: {res.stderr}")
            else:
                self.assertNotEqual(res.returncode, 0, f"case {(ev, rtype, rname, target)} unexpectedly passed")

        # 3. Execute the exact embedded 6-artifact validator from both publish jobs on synthetic dirs
        for pub_job in ("publish-testpypi", "publish-pypi"):
            val_step = next(
                s for s in jobs[pub_job]["steps"] if "Verify exact 6 distribution files" in s.get("name", "")
            )
            val_src = val_step["run"].split("python3 - <<'EOF'\n", 1)[1].split("\nEOF", 1)[0]
            valid_files = [
                f"ruspell-{pkg_ver}.tar.gz",
                f"ruspell-{pkg_ver}-py3-none-manylinux_2_28_x86_64.manylinux2014_x86_64.whl",
                f"ruspell-{pkg_ver}-py3-none-manylinux_2_28_aarch64.whl",
                f"ruspell-{pkg_ver}-py3-none-macosx_11_0_arm64.whl",
                f"ruspell-{pkg_ver}-py3-none-macosx_11_0_x86_64.whl",
                f"ruspell-{pkg_ver}-py3-none-win_amd64.whl",
            ]
            with tempfile.TemporaryDirectory(prefix="ruspell_dist_val_") as td:
                td_p = Path(td)
                # Valid exact 6 files (including compound auditwheel tag)
                d_ok = td_p / "ok"
                (d_ok / "all-dist").mkdir(parents=True)
                for fn in valid_files:
                    (d_ok / "all-dist" / fn).write_bytes(b"ok")
                r_ok = subprocess.run(
                    [sys.executable, "-c", val_src],
                    cwd=d_ok,
                    env={**os.environ, "PKG_VERSION": pkg_ver},
                    capture_output=True,
                    text=True,
                )
                self.assertEqual(r_ok.returncode, 0, f"{pub_job} valid 6-file check failed: {r_ok.stderr}")
                self.assertTrue((d_ok / "SHA256SUMS.txt").is_file())

                # Negative cases: extra file, duplicate slot / missing platform, wrong version, subdir
                bad_cases = {
                    "extra_file": valid_files + ["unexpected.whl"],
                    "duplicate_slot": valid_files[:-1] + [f"ruspell-{pkg_ver}-py3-none-macosx_11_0_arm64.whl.dup"],
                    "wrong_version": [f.replace(pkg_ver, "9.9.9") if f.endswith(".tar.gz") else f for f in valid_files],
                    "wrong_abi": valid_files[:-1] + [f"ruspell-{pkg_ver}-cp312-cp312-win_amd64.whl"],
                }
                for case_name, files in bad_cases.items():
                    d_bad = td_p / case_name
                    (d_bad / "all-dist").mkdir(parents=True)
                    for fn in files:
                        (d_bad / "all-dist" / fn).write_bytes(b"x")
                    r_bad = subprocess.run(
                        [sys.executable, "-c", val_src],
                        cwd=d_bad,
                        env={**os.environ, "PKG_VERSION": pkg_ver},
                        capture_output=True,
                        text=True,
                    )
                    self.assertNotEqual(r_bad.returncode, 0, f"{pub_job} accepted bad case {case_name}")

                # Duplicate exact platform (two linux x86_64 variants, missing win_amd64)
                d_dup = td_p / "dup_linux"
                (d_dup / "all-dist").mkdir(parents=True)
                for fn in valid_files[:-1] + [f"ruspell-{pkg_ver}-py3-none-manylinux_2_28_x86_64.whl"]:
                    (d_dup / "all-dist" / fn).write_bytes(b"x")
                r_dup = subprocess.run(
                    [sys.executable, "-c", val_src],
                    cwd=d_dup,
                    env={**os.environ, "PKG_VERSION": pkg_ver},
                    capture_output=True,
                    text=True,
                )
                self.assertNotEqual(r_dup.returncode, 0, f"{pub_job} accepted duplicate linux x86_64 slot")

                # Subdirectory inside all-dist/
                d_sub = td_p / "subdir"
                (d_sub / "all-dist" / "nested").mkdir(parents=True)
                for fn in valid_files[:-1]:
                    (d_sub / "all-dist" / fn).write_bytes(b"x")
                r_sub = subprocess.run(
                    [sys.executable, "-c", val_src],
                    cwd=d_sub,
                    env={**os.environ, "PKG_VERSION": pkg_ver},
                    capture_output=True,
                    text=True,
                )
                self.assertNotEqual(r_sub.returncode, 0, f"{pub_job} accepted nested subdirectory")


if __name__ == "__main__":
    unittest.main()
