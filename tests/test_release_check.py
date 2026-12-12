"""Unit tests for tools/release_check.py version, RESULTS.md, SVG infographic, and backlink gates."""
from __future__ import annotations

import importlib.util
import json
import shutil
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def _load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def _make_release_fixture(dst: Path, target_version: str) -> dict:
    """Build a self-contained synthetic release tree for any target SemVer (0.5.1, 1.0.0, 0.6.0-dev)
    with fixed synthetic model_version='2099.01.1', freshly rendered RESULTS.md, and freshly rendered 4 SVGs."""
    rc = _load_module("_rc_fixture_ver", ROOT / "tools/release_check.py")
    errs: list[str] = []
    cur_ver, _, _ = rc.check_versions(errs)
    assert not errs and cur_ver

    # Copy generator scripts verbatim
    for script_rel in ("benchmarks/render_charts.py", "benchmarks/compare_models.py"):
        dst_p = dst / script_rel
        dst_p.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(ROOT / script_rel, dst_p)

    # Read original manifest model_version so fixture docs replace it deterministically
    orig_manifest = json.loads((ROOT / "model/manifest.json").read_text(encoding="utf-8"))
    orig_model_ver = str(orig_manifest.get("model_version", ""))

    # Copy text/metadata files replacing cur_ver -> target_version
    for rel in (
        "README.md",
        "cmd/ruspell-wasm/README.md",
        "pyproject.toml",
        "doc.go",
        "packaging/conda-forge/recipe.yaml",
        "packaging/conda-forge/README.md",
        "examples/notebooks/README.md",
        "examples/notebooks/01_spellcheck_and_benchmarks.ipynb",
        "examples/notebooks/02_python_bindings_and_batch.ipynb",
    ):
        src = ROOT / rel
        target = dst / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        content = src.read_text(encoding="utf-8")
        if target_version != cur_ver:
            content = content.replace(cur_ver, target_version)
        if rel == "cmd/ruspell-wasm/README.md" and orig_model_ver:
            content = content.replace(orig_model_ver, "2099.01.1")
        target.write_text(content, encoding="utf-8")

    # Build deterministic synthetic manifest.json + results.json with fixed model_version & counts
    manifest = dict(orig_manifest)
    manifest["model_version"] = "2099.01.1"
    manifest["counts"] = {"unigrams": 65000, "valid_words": 2999372, "bigrams": 500000}
    (dst / "model").mkdir(parents=True, exist_ok=True)
    (dst / "model/manifest.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")

    results_data = json.loads((ROOT / "benchmarks/results.json").read_text(encoding="utf-8"))
    results_data["environment"]["ruspell_version"] = target_version
    results_data["environment"]["model_version"] = "2099.01.1"
    results_data["environment"]["unigrams"] = 65000
    results_data["environment"]["valid_words"] = 65000 + 2999372
    results_data["environment"]["bigrams"] = 500000
    for m in results_data.get("models", []):
        if m.get("key") == "ruspell_safe":
            m["model"] = f"ruspell {target_version} (Safe, Go)"
        elif m.get("key") == "ruspell_balanced":
            m["model"] = f"ruspell {target_version} (Balanced, Go)"
    if results_data.get("ablation"):
        results_data["ablation"][-1]["label"] = (
            f"5. + Контекстная правка редких слов (полный ruspell {target_version})"
        )
    supp = results_data.get("v040_supplementary")
    if isinstance(supp, dict):
        supp["version"] = target_version
        for blk_key in ("python_batch_50k_lines", "wasm_browser_profiles"):
            blk = supp.get(blk_key)
            if isinstance(blk, dict):
                blk["eval_version"] = target_version
                blk["model_version"] = "2099.01.1"
        d4 = supp.get("verified_4domain_eval_summary")
        if isinstance(d4, dict):
            d4["eval_version"] = target_version
            d4["model_version"] = "2099.01.1"
            if d4.get("results"):
                d4["results"][0]["model"] = f"ruspell {target_version} (Safe, Go)"

    (dst / "benchmarks/results.json").write_text(
        json.dumps(results_data, ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )

    # Render RESULTS.md and all 4 SVGs directly from the fixture's results.json
    cm = _load_module("_rc_fixture_cm", dst / "benchmarks/compare_models.py")
    (dst / "benchmarks/RESULTS.md").write_bytes(cm.render_results_md(results_data).encode("utf-8"))

    charts = _load_module("_rc_fixture_charts", dst / "benchmarks/render_charts.py")
    assets_dir = dst / "assets"
    assets_dir.mkdir(parents=True, exist_ok=True)
    for theme, palette in charts.THEMES.items():
        (assets_dir / f"benchmark-{theme}.svg").write_bytes(
            charts.render_benchmark(theme, palette, results_data).encode("utf-8")
        )
        (assets_dir / f"pipeline-{theme}.svg").write_bytes(
            charts.render_pipeline(theme, palette, results_data).encode("utf-8")
        )
    return results_data


class TestReleaseCheckInfographicsAndVersions(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.rc = _load_module("_ruspell_release_check_mod", ROOT / "tools/release_check.py")
        errs: list[str] = []
        cls.repo_version, _, _ = cls.rc.check_versions(errs)
        assert not errs and cls.repo_version

    def test_current_repo_passes_strict_gates(self) -> None:
        errors: list[str] = []
        notes: list[str] = []
        self.rc.check_benchmarks_sync(self.repo_version, True, errors, notes, root=ROOT)
        self.rc.check_infographics_and_public_versions(self.repo_version, True, errors, root=ROOT)
        self.assertEqual(errors, [])

    def test_independent_fixtures_051_100_and_dev_pass(self) -> None:
        for ver in ("0.5.1", "1.0.0", "0.6.0-dev"):
            with tempfile.TemporaryDirectory(prefix=f"ruspell_rc_{ver}_") as td:
                root = Path(td)
                _make_release_fixture(root, ver)
                errors: list[str] = []
                notes: list[str] = []
                self.rc.check_benchmarks_sync(ver, True, errors, notes, root=root)
                self.rc.check_infographics_and_public_versions(ver, True, errors, root=root)
                self.assertEqual(errors, [], f"version {ver} fixture failed: {errors}")

    def test_explicit_historical_section_in_readme_is_allowed(self) -> None:
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_hist_") as td:
            root = Path(td)
            _make_release_fixture(root, "1.0.0")
            readme = root / "README.md"
            readme.write_text(
                readme.read_text(encoding="utf-8")
                + "\n\n## Было → Стало (история версий)\n\n"
                + "| ruspell 0.4.3 (Safe, Go) | 61.0% |\n"
                + "Архивный релиз: https://github.com/DimaKorshikov/ruspeller/releases/tag/v0.4.3\n",
                encoding="utf-8",
            )
            errors: list[str] = []
            self.rc.check_infographics_and_public_versions("1.0.0", True, errors, root=root)
            self.assertEqual(errors, [])

    def test_svg_stale_version_crlf_missing_file_missing_generator_and_missing_theme_fail(self) -> None:
        # 1. Stale version inside SVG
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_svg1_") as td:
            root = Path(td)
            _make_release_fixture(root, "0.5.1")
            svg = root / "assets/benchmark-light.svg"
            orig = svg.read_text(encoding="utf-8")
            mut = orig.replace("ruspell 0.5.1", "ruspell 0.4.3")
            self.assertNotEqual(mut, orig)
            svg.write_text(mut, encoding="utf-8")
            errors: list[str] = []
            self.rc.check_infographics_and_public_versions("0.5.1", True, errors, root=root)
            joined = "\n".join(errors)
            self.assertIn("out of sync", joined)
            self.assertIn("stale version 'ruspell 0.4.3'", joined)

        # 2. CRLF byte drift (visually identical text, different UTF-8 bytes!)
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_svg2_") as td:
            root = Path(td)
            _make_release_fixture(root, "0.5.1")
            svg = root / "assets/pipeline-dark.svg"
            orig_b = svg.read_bytes()
            mut_b = orig_b.replace(b"\n", b"\r\n")
            self.assertNotEqual(mut_b, orig_b)
            svg.write_bytes(mut_b)
            errors = []
            self.rc.check_infographics_and_public_versions("0.5.1", True, errors, root=root)
            self.assertIn("assets/pipeline-dark.svg is out of sync", "\n".join(errors))

        # 3. Missing SVG file
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_svg3_") as td:
            root = Path(td)
            _make_release_fixture(root, "0.5.1")
            (root / "assets/benchmark-dark.svg").unlink()
            errors = []
            self.rc.check_infographics_and_public_versions("0.5.1", True, errors, root=root)
            self.assertIn("Missing required SVG chart: assets/benchmark-dark.svg", "\n".join(errors))

        # 4. Missing render_charts.py must FAIL loudly
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_svg4_") as td:
            root = Path(td)
            _make_release_fixture(root, "0.5.1")
            (root / "benchmarks/render_charts.py").unlink()
            errors = []
            self.rc.check_infographics_and_public_versions("0.5.1", True, errors, root=root)
            self.assertIn("benchmarks/render_charts.py is REQUIRED", "\n".join(errors))

        # 5. Missing theme in THEMES must FAIL instead of skipping dark SVGs
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_svg5_") as td:
            root = Path(td)
            _make_release_fixture(root, "0.5.1")
            rc_script = root / "benchmarks/render_charts.py"
            orig = rc_script.read_text(encoding="utf-8")
            mut = orig.replace('"dark": {', '"night": {')
            self.assertNotEqual(mut, orig)
            rc_script.write_text(mut, encoding="utf-8")
            errors = []
            self.rc.check_infographics_and_public_versions("0.5.1", True, errors, root=root)
            self.assertIn("missing required theme 'dark'", "\n".join(errors))

        # 6. Pipeline SVG missing current version must FAIL
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_svg6_") as td:
            root = Path(td)
            _make_release_fixture(root, "0.5.1")
            svg = root / "assets/pipeline-light.svg"
            orig = svg.read_text(encoding="utf-8")
            mut = orig.replace("ruspell 0.5.1", "ruspell")
            self.assertNotEqual(mut, orig)
            svg.write_text(mut, encoding="utf-8")
            errors = []
            self.rc.check_infographics_and_public_versions("0.5.1", True, errors, root=root)
            joined = "\n".join(errors)
            self.assertIn("assets/pipeline-light.svg does not display current version 'ruspell 0.5.1'", joined)

    def test_results_md_metric_drift_and_json_ablation_prerelease_suffix_fail(self) -> None:
        # 1. Tampering F1 metric (62.0 -> 12.0) or bigrams counter in RESULTS.md MUST fail byte-exact check!
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_rmd_metric_") as td:
            root = Path(td)
            results_data = _make_release_fixture(root, "0.5.1")
            safe_f1 = f"**{results_data['models'][0]['ruspellru']['f1']:.1f}**"
            alt_f1 = "**12.0**" if safe_f1 != "**12.0**" else "**13.0**"
            rmd = root / "benchmarks/RESULTS.md"
            orig = rmd.read_text(encoding="utf-8")
            mut = orig.replace(safe_f1, alt_f1, 1)
            self.assertNotEqual(mut, orig)
            rmd.write_text(mut, encoding="utf-8")

            errors: list[str] = []
            notes: list[str] = []
            self.rc.check_benchmarks_sync("0.5.1", True, errors, notes, root=root)
            self.assertIn("benchmarks/RESULTS.md is out of sync", "\n".join(errors))

        # 2. Tampering results.json: stale eval_version + prerelease suffix ("0.5.1-dev") on release 0.5.1
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_json_") as td:
            root = Path(td)
            _make_release_fixture(root, "0.5.1")
            res_p = root / "benchmarks/results.json"
            data = json.loads(res_p.read_text(encoding="utf-8"))
            data["environment"]["model_version"] = "2099.01.10"
            data["v040_supplementary"]["verified_4domain_eval_summary"]["eval_version"] = "0.4.3"
            data["v040_supplementary"]["verified_4domain_eval_summary"]["results"][0]["model"] = "ruspell 0.4.3 (Safe, Go)"
            data["ablation"][-1]["label"] = "5. + Контекстная правка (полный ruspell 0.5.1-dev)"
            res_p.write_text(json.dumps(data, ensure_ascii=False), encoding="utf-8")

            errors = []
            notes = []
            self.rc.check_benchmarks_sync("0.5.1", True, errors, notes, root=root)
            joined = "\n".join(errors)
            self.assertIn("model_version='2099.01.10' != manifest '2099.01.1'", joined)
            self.assertIn("eval_version='0.4.3'", joined)
            self.assertIn("top row 'ruspell 0.4.3 (Safe, Go)'", joined)
            self.assertIn("final ablation label", joined)

    def test_readme_alt_ablation_colab_and_tag_urls_fail(self) -> None:
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_readme_") as td:
            root = Path(td)
            _make_release_fixture(root, "0.5.1")
            readme = root / "README.md"
            orig = readme.read_text(encoding="utf-8")
            txt = orig
            txt = txt.replace('alt="Release v0.5.1"', 'alt="Release v0.4.3"', 1)
            txt = txt.replace("(полный `0.5.1`)", "(полный `0.4.3`)", 1)
            txt = txt.replace(
                "colab.research.google.com/github/DimaKorshikov/ruspeller/blob/v0.5.1/",
                "colab.research.google.com/github/DimaKorshikov/ruspeller/blob/v0.4.3/",
                1,
            )
            txt = txt.replace("/v0.5.1/assets/benchmark-light.svg", "/v0.4.3/assets/benchmark-light.svg", 1)
            self.assertNotEqual(txt, orig)
            readme.write_text(txt, encoding="utf-8")

            errors: list[str] = []
            self.rc.check_infographics_and_public_versions("0.5.1", True, errors, root=root)
            joined = "\n".join(errors)
            self.assertIn('alt="Release v0.5.1"', joined)
            self.assertIn("(полный `0.5.1`)", joined)
            self.assertIn("stale Colab tag v0.4.3", joined)
            self.assertIn("stale tag URL v0.4.3", joined)

    def test_readme_stale_metrics_f1_broken_speed_rss_and_ablation_fail(self) -> None:
        """Mutating F1, Broken Rate, Speed, RSS, or ablation numbers while keeping the right version MUST fail."""
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_readme_num_") as td:
            root = Path(td)
            results_data = _make_release_fixture(root, "0.5.1")
            readme = root / "README.md"
            orig = readme.read_text(encoding="utf-8")

            # Compute exact current values directly from results_data so the test stays version/run independent.
            models = {m["key"]: m for m in results_data["models"] if m.get("status") == "ok"}
            safe = models["ruspell_safe"]
            mu = safe["multidomain"]
            tp = mu["tp"]
            att = tp + mu["wrong_fix_on_typo"] + mu["broken_clean"] + mu.get("extra_insertions", 0)
            p = 100.0 * tp / att
            r = 100.0 * tp / mu["gold_edits"]
            mu_f1 = f"{(2.0 * p * r / (p + r)):.1f}%"
            mu_brk_2 = f"{(100.0 * mu['broken_clean'] / mu['clean_words']):.2f}%"
            safe_rss = f"{float(safe['peak_rss_mb']):.1f} МиБ†"
            safe_wps = f"{int(round(safe['words_per_sec'])):,}".replace(",", " ")

            # 1. Tamper all occurrences of MultidomainGold F1 (hero + main table + ablation)
            mut_f1 = orig.replace(mu_f1, "11.6%")
            self.assertNotEqual(mut_f1, orig)
            readme.write_text(mut_f1, encoding="utf-8")
            errors: list[str] = []
            self.rc.check_infographics_and_public_versions("0.5.1", True, errors, root=root)
            joined = "\n".join(errors)
            self.assertIn("README.md hero summary out of sync", joined)
            self.assertIn("README.md main benchmark row for 'ruspell_safe' out of sync", joined)
            self.assertIn("README.md ablation row for 'full_v020' out of sync", joined)

            # 2. Tamper Broken Rate, Peak RSS, and Speed individually while preserving version and F1
            for label, old, new, expected_err in [
                ("broken", f"/ {mu_brk_2} |", "/ 9.99% |", "main benchmark row for 'ruspell_safe'"),
                ("rss", safe_rss, "99.9 МиБ†", "main benchmark row for 'ruspell_safe'"),
                ("speed", f"| {safe_wps} |", "| 12 345 |", "main benchmark row for 'ruspell_safe'"),
                ("hero_speed", f"· {safe_wps} ", "· 12 345 ", "hero summary speed out of sync"),
            ]:
                mut = orig.replace(old, new, 1)
                self.assertNotEqual(mut, orig, f"fixture missing {old!r} for {label}")
                readme.write_text(mut, encoding="utf-8")
                errors = []
                self.rc.check_infographics_and_public_versions("0.5.1", True, errors, root=root)
                self.assertIn(expected_err, "\n".join(errors), f"mutation {label} was not caught: {errors}")

    def test_hijacked_homepage_and_conda_readme_root_link_fail(self) -> None:
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_links_") as td:
            root = Path(td)
            _make_release_fixture(root, "0.5.1")
            # Hijack Homepage in pyproject.toml while keeping /tools/ and /api/ intact!
            pyp = root / "pyproject.toml"
            orig = pyp.read_text(encoding="utf-8")
            mut = orig.replace('Homepage = "https://rulemma.ru/"', 'Homepage = "https://evil.example/"')
            self.assertNotEqual(mut, orig)
            pyp.write_text(mut, encoding="utf-8")

            # Hijack homepage in conda-forge recipe while leaving description intact!
            rec = root / "packaging/conda-forge/recipe.yaml"
            orig = rec.read_text(encoding="utf-8")
            mut = orig.replace("homepage: https://rulemma.ru/", "homepage: https://evil.example/")
            self.assertNotEqual(mut, orig)
            rec.write_text(mut, encoding="utf-8")

            # Replace root link in doc.go while leaving /tools/ and /api/ intact!
            doc_go = root / "doc.go"
            orig = doc_go.read_text(encoding="utf-8")
            mut = orig.replace("ecosystem: https://rulemma.ru/", "ecosystem: https://evil.example/")
            self.assertNotEqual(mut, orig)
            doc_go.write_text(mut, encoding="utf-8")

            # Replace root link in conda-forge README with subpath /tools/ (must NOT pass as root link!)
            cr = root / "packaging/conda-forge/README.md"
            orig = cr.read_text(encoding="utf-8")
            mut = orig.replace("(https://rulemma.ru/)", "(https://rulemma.ru/tools/)")
            self.assertNotEqual(mut, orig)
            cr.write_text(mut, encoding="utf-8")

            # Release check catches all 4 (including conda README exact root link)
            errors: list[str] = []
            self.rc.check_infographics_and_public_versions("0.5.1", True, errors, root=root)
            joined = "\n".join(errors)
            self.assertIn("pyproject.toml [project.urls].Homepage", joined)
            self.assertIn("packaging/conda-forge/recipe.yaml missing exact 'homepage: https://rulemma.ru/'", joined)
            self.assertIn("doc.go missing exact root backlink", joined)
            self.assertIn("packaging/conda-forge/README.md missing exact root Markdown link", joined)

            # Dev version STILL enforces core backlinks!
            dev_errors: list[str] = []
            self.rc.check_infographics_and_public_versions("0.6.0-dev", True, dev_errors, root=root)
            self.assertIn("pyproject.toml [project.urls].Homepage", "\n".join(dev_errors))

    def test_notebook_executable_release_tag_colab_and_conda_readme_stale_versions_fail(self) -> None:
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_nb_") as td:
            root = Path(td)
            _make_release_fixture(root, "0.5.1")
            # 1. Commented-out RELEASE_TAG + +build.1 header metadata MUST both fail!
            nb = root / "examples/notebooks/01_spellcheck_and_benchmarks.ipynb"
            nb_data = json.loads(nb.read_text(encoding="utf-8"))
            nb_data["cells"][0]["source"] = [
                ln.replace("ruspell v0.5.1", "ruspell v0.5.1+build.1")
                for ln in nb_data["cells"][0]["source"]
            ]
            commented = False
            for c in nb_data["cells"]:
                if c.get("cell_type") == "code":
                    new_src = []
                    for ln in c["source"]:
                        if ln.startswith("RELEASE_TAG ="):
                            new_src.append("# " + ln)
                            commented = True
                        else:
                            new_src.append(ln)
                    c["source"] = new_src
            self.assertTrue(commented)
            nb.write_text(json.dumps(nb_data, ensure_ascii=False, indent=1), encoding="utf-8")

            # 2. Separate Colab URL tamper cases: .ipynb.bak, -dev, and +build.1 MUST each fail independently!
            for label, repl in (
                ("bak", lambda s: s.replace(".ipynb)", ".ipynb.bak)")),
                ("dev", lambda s: s.replace("/blob/v0.5.1/", "/blob/v0.5.1-dev/")),
                ("build", lambda s: s.replace("/blob/v0.5.1/", "/blob/v0.5.1+build.1/")),
            ):
                with tempfile.TemporaryDirectory(prefix=f"ruspell_rc_colab_{label}_") as ctd:
                    croot = Path(ctd)
                    _make_release_fixture(croot, "0.5.1")
                    cnb = croot / "examples/notebooks/02_python_bindings_and_batch.ipynb"
                    orig_c = cnb.read_text(encoding="utf-8")
                    mut_c = repl(orig_c)
                    self.assertNotEqual(mut_c, orig_c)
                    cnb.write_text(mut_c, encoding="utf-8")
                    cerrs: list[str] = []
                    self.rc.check_infographics_and_public_versions("0.5.1", True, cerrs, root=croot)
                    cjoined = "\n".join(cerrs)
                    self.assertIn("02_python_bindings_and_batch.ipynb missing exact Colab URL", cjoined, label)

            # 3. H1 heading empty/missing version + RAW_BASE before RELEASE_TAG + target Load MUST fail!
            nb2 = root / "examples/notebooks/02_python_bindings_and_batch.ipynb"
            nb2_data = json.loads(nb2.read_text(encoding="utf-8"))
            nb2_data["cells"][0]["source"][0] = "#\n"
            swapped = False
            for c in nb2_data["cells"]:
                if c.get("cell_type") == "code":
                    src = c["source"]
                    for idx in range(len(src) - 1):
                        if src[idx].startswith("RELEASE_TAG =") and "RELEASE_TAG" in src[idx + 1]:
                            src[idx], src[idx + 1] = src[idx + 1], src[idx]
                            swapped = True
                            break
            self.assertTrue(swapped)
            nb2.write_text(json.dumps(nb2_data, ensure_ascii=False, indent=1), encoding="utf-8")

            cr = root / "packaging/conda-forge/README.md"
            orig3 = cr.read_text(encoding="utf-8")
            mut3 = orig3.replace("/0.5.1/json", "/0.4.3/json")
            self.assertNotEqual(mut3, orig3)
            cr.write_text(mut3, encoding="utf-8")

            errors: list[str] = []
            self.rc.check_infographics_and_public_versions("0.5.1", True, errors, root=root)
            joined = "\n".join(errors)
            self.assertIn("01_spellcheck_and_benchmarks.ipynb missing executable code assignment RELEASE_TAG", joined)
            self.assertIn("01_spellcheck_and_benchmarks.ipynb header mentions stale version v0.5.1+build.1", joined)
            self.assertIn("02_python_bindings_and_batch.ipynb missing H1 heading", joined)
            self.assertIn("02_python_bindings_and_batch.ipynb reads RELEASE_TAG before assignment", joined)
            self.assertIn("packaging/conda-forge/README.md has stale PyPI JSON URL version '0.4.3'", joined)

    def test_supplementary_python_batch_and_wasm_stale_versions_fail(self) -> None:
        for field_path, tamper_fn, expected_msg in (
            (
                "supp_version",
                lambda s: s.__setitem__("version", "0.4.0"),
                "v040_supplementary.version='0.4.0' != '0.5.1'",
            ),
            (
                "py_eval_ver",
                lambda s: s["python_batch_50k_lines"].__setitem__("eval_version", "0.4.0"),
                "python_batch_50k_lines.eval_version='0.4.0' != '0.5.1'",
            ),
            (
                "py_model_ver",
                lambda s: s["python_batch_50k_lines"].__setitem__("model_version", "2026.12.1"),
                "python_batch_50k_lines.model_version='2026.12.1' != '2099.01.1'",
            ),
            (
                "wasm_eval_ver",
                lambda s: s["wasm_browser_profiles"].__setitem__("eval_version", "0.4.0"),
                "wasm_browser_profiles.eval_version='0.4.0' != '0.5.1'",
            ),
            (
                "wasm_model_ver",
                lambda s: s["wasm_browser_profiles"].__setitem__("model_version", "2026.12.1"),
                "wasm_browser_profiles.model_version='2026.12.1' != '2099.01.1'",
            ),
            (
                "d4_model_ver",
                lambda s: s["verified_4domain_eval_summary"].__setitem__("model_version", "2026.12.1"),
                "verified_4domain_eval_summary.model_version='2026.12.1' != '2099.01.1'",
            ),
            (
                "missing_d4",
                lambda s: s.pop("verified_4domain_eval_summary", None),
                "v040_supplementary missing 'verified_4domain_eval_summary'",
            ),
            (
                "missing_py_batch",
                lambda s: s.pop("python_batch_50k_lines", None),
                "v040_supplementary missing 'python_batch_50k_lines'",
            ),
            (
                "missing_wasm",
                lambda s: s.pop("wasm_browser_profiles", None),
                "v040_supplementary missing 'wasm_browser_profiles'",
            ),
            (
                "empty_d4_results",
                lambda s: s["verified_4domain_eval_summary"].__setitem__("results", []),
                "verified_4domain_eval_summary top row None != ruspell 0.5.1",
            ),
        ):
            with tempfile.TemporaryDirectory(prefix=f"ruspell_rc_{field_path}_") as td:
                root = Path(td)
                data = _make_release_fixture(root, "0.5.1")
                tamper_fn(data["v040_supplementary"])
                (root / "benchmarks/results.json").write_text(
                    json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
                )
                cm = _load_module(f"_rc_cm_{field_path}", root / "benchmarks/compare_models.py")
                (root / "benchmarks/RESULTS.md").write_bytes(cm.render_results_md(data).encode("utf-8"))
                errors: list[str] = []
                notes: list[str] = []
                self.rc.check_benchmarks_sync("0.5.1", True, errors, notes, root=root)
                self.assertIn(expected_msg, "\n".join(errors), field_path)

        # Removing the entire v040_supplementary object (even with re-rendered RESULTS.md) MUST fail!
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_missing_supp_") as td:
            root = Path(td)
            data = _make_release_fixture(root, "0.5.1")
            data.pop("v040_supplementary", None)
            (root / "benchmarks/results.json").write_text(
                json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
            )
            cm = _load_module("_rc_cm_missing_supp", root / "benchmarks/compare_models.py")
            (root / "benchmarks/RESULTS.md").write_bytes(cm.render_results_md(data).encode("utf-8"))
            errors = []
            notes = []
            self.rc.check_benchmarks_sync("0.5.1", True, errors, notes, root=root)
            self.assertIn("missing non-empty 'v040_supplementary'", "\n".join(errors))

    def test_wasm_readme_stale_version_model_and_size_fail(self) -> None:
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_wasm_ver_") as td:
            root = Path(td)
            _make_release_fixture(root, "0.5.2")
            wr = root / "cmd/ruspell-wasm/README.md"
            wr.write_text(wr.read_text(encoding="utf-8").replace("`v0.5.2`", "`v0.4.0`"), encoding="utf-8")
            errors: list[str] = []
            self.rc.check_infographics_and_public_versions("0.5.2", True, errors, root=root)
            joined = "\n".join(errors)
            self.assertIn("cmd/ruspell-wasm/README.md does not mention current version 'v0.5.2'", joined)
            self.assertIn("stale version 'v0.4.0'", joined)

        # Mutate ONLY the FIRST of the two thin rows (wire + boot_ms) while keeping the second row intact
        with tempfile.TemporaryDirectory(prefix="ruspell_rc_wasm_row_") as td:
            root = Path(td)
            data = _make_release_fixture(root, "0.5.2")
            wr = root / "cmd/ruspell-wasm/README.md"
            wp = data["v040_supplementary"]["wasm_browser_profiles"]
            thin_w = wp["web_worker_1x"]["thin"]
            txt = wr.read_text(encoding="utf-8").replace("`2099.01.1`", "`2026.01.0`")
            txt = txt.replace(f"`{float(thin_w['wire_kb']):.1f} КиБ`", "`877.0 КиБ`", 1)
            txt = txt.replace(f"`{float(thin_w['boot_ms']):.1f} мс`", "`43.0 мс`", 1)
            # Also tamper load_model_ms on core_full worker row
            cf_w = wp["web_worker_1x"]["core_full"]
            txt = txt.replace(f"`{float(cf_w['load_model_ms']) / 1000.0:.2f} с`", "`99.99 с`", 1)
            wr.write_text(txt, encoding="utf-8")
            errors = []
            self.rc.check_infographics_and_public_versions("0.5.2", True, errors, root=root)
            joined = "\n".join(errors)
            self.assertIn("missing current WASM model_version '`2099.01.1`'", joined)
            self.assertIn("row [thin / web_worker_1x] wire cell='`877.0 КиБ`'", joined)
            self.assertIn("row [thin / web_worker_1x] boot_ms cell='`43.0 мс`'", joined)
            self.assertIn("row [core_full / web_worker_1x] load_model_ms cell='`99.99 с`'", joined)
            # Ensure the untouched second thin row did not produce a false error
            self.assertNotIn("row [thin / main_thread_direct_cpu_4x]", joined)


if __name__ == "__main__":
    unittest.main()
