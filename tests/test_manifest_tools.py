import gzip
import importlib.util
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
TOOLS_DIR = ROOT / "tools"
UPDATE_MANIFEST = TOOLS_DIR / "update_manifest.py"
BUILD_MODEL = TOOLS_DIR / "build_model.py"

if str(TOOLS_DIR) not in sys.path:
    sys.path.insert(0, str(TOOLS_DIR))
import update_manifest  # noqa: E402


def _load_build_model_module():
    spec = importlib.util.spec_from_file_location("build_model_mod", BUILD_MODEL)
    mod = importlib.util.module_from_spec(spec)
    assert spec.loader is not None
    spec.loader.exec_module(mod)
    return mod


class TestManifestAndModelTools(unittest.TestCase):
    def _create_mini_model(self, model_dir: Path, with_bigrams: bool = True, word: str = "привет") -> None:
        model_dir.mkdir(parents=True, exist_ok=True)
        with gzip.open(model_dir / "unigrams.tsv.gz", "wt", encoding="utf-8") as f:
            f.write("# word\tfreq\n")
            f.write(f"{word}\t1000\n")
            f.write("мир\t900\n")
        with gzip.open(model_dir / "valid_words.fc.gz", "wt", encoding="utf-8") as f:
            f.write("# prefix_len\tsuffix\n")
            f.write("0\tмир\n")
            f.write(f"0\t{word}\n")
        if with_bigrams:
            with gzip.open(model_dir / "bigrams.tsv.gz", "wt", encoding="utf-8") as f:
                f.write("# w1\tw2\tfreq\n")
                f.write(f"{word}\tмир\t500\n")
        file_licenses = {
            "unigrams.tsv.gz": "CC-BY-SA-3.0",
            "valid_words.fc.gz": "CC-BY-SA-3.0",
        }
        if with_bigrams:
            file_licenses["bigrams.tsv.gz"] = "CC-BY-SA-3.0"
        seed = {
            "schema_version": 1,
            "model_version": "2026.11.9",
            "engine_min_version": "0.2.0" if with_bigrams else "0.1.0",
            "provenance": {
                "code_license": "MIT",
                "model_data_license": "CC-BY-SA-3.0",
                "file_licenses": file_licenses,
            },
        }
        (model_dir / "manifest.json").write_text(
            json.dumps(seed, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
        )
        # Write exact SHA-256 & counts via update_manifest.build_manifest
        m = update_manifest.build_manifest(
            model_dir,
            model_version="2026.11.9",
            engine_min_version="0.2.0" if with_bigrams else "0.1.0",
            provenance=seed["provenance"],
        )
        (model_dir / "manifest.json").write_text(
            json.dumps(m, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
        )

    def test_update_manifest_preserves_versions_and_enforces_engine_min_for_bigrams(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            mdir = Path(tmp) / "model"
            self._create_mini_model(mdir, with_bigrams=True)

            # Re-running update_manifest WITHOUT explicit version flags MUST preserve
            # existing model_version and engine_min_version instead of downgrading!
            p2 = subprocess.run(
                [sys.executable, str(UPDATE_MANIFEST), "--model-dir", str(mdir)],
                capture_output=True,
                text=True,
            )
            self.assertEqual(p2.returncode, 0, f"re-run update_manifest failed: {p2.stderr}")
            manifest = json.loads((mdir / "manifest.json").read_text(encoding="utf-8"))
            self.assertEqual(manifest["model_version"], "2026.11.9")
            self.assertEqual(manifest["engine_min_version"], "0.2.0")

            # --check must pass on valid manifest
            p_ok = subprocess.run(
                [sys.executable, str(UPDATE_MANIFEST), "--model-dir", str(mdir), "--check"],
                capture_output=True,
                text=True,
            )
            self.assertEqual(p_ok.returncode, 0, f"--check failed unexpectedly: {p_ok.stderr}")

            # Explicit downgrade attempt to engine_min_version=0.1.0 with bigrams MUST fail
            p_bad_write = subprocess.run(
                [
                    sys.executable,
                    str(UPDATE_MANIFEST),
                    "--model-dir",
                    str(mdir),
                    "--engine-min-version",
                    "0.1.0",
                ],
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(
                p_bad_write.returncode,
                0,
                "update_manifest must reject engine_min_version < 0.2.0 when bigrams are present",
            )

            # Tampering manifest.json directly to engine_min_version=0.1.0 or 0.2.0-rc.1 MUST be caught by --check!
            for bad_ver in ("0.1.0", "0.2.0-rc.1", "0.02.0"):
                manifest["engine_min_version"] = bad_ver
                (mdir / "manifest.json").write_text(
                    json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
                )
                p_check_fail = subprocess.run(
                    [sys.executable, str(UPDATE_MANIFEST), "--model-dir", str(mdir), "--check"],
                    capture_output=True,
                    text=True,
                )
                self.assertNotEqual(
                    p_check_fail.returncode,
                    0,
                    f"--check must fail when manifest has bigrams with engine_min_version={bad_ver!r}",
                )

    def test_build_manifest_semver_and_engine_min_enforcement(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            mdir = Path(tmp) / "model"
            self._create_mini_model(mdir, with_bigrams=True)

            # Direct calls to build_manifest (used by build_model.py too) must reject < 0.2.0 & malformed SemVer
            for bad_ver in ("0.1.0", "0.2.0-rc.1", "0.02.0", "0.2.0+", " 0.2.0"):
                with self.assertRaises(ValueError, msg=f"build_manifest should reject {bad_ver!r}"):
                    update_manifest.build_manifest(mdir, engine_min_version=bad_ver)

            # Valid SemVer with build metadata >= 0.2.0 MUST succeed
            m = update_manifest.build_manifest(mdir, engine_min_version="0.2.0+build.1")
            self.assertEqual(m["engine_min_version"], "0.2.0+build.1")
            self.assertEqual(update_manifest.compare_semver("0.2.0-rc.1", "0.2.0"), -1)
            self.assertEqual(update_manifest.compare_semver("0.2.0+meta", "0.2.0"), 0)

    def test_build_model_missing_bigrams_and_bad_engine_min_fail_before_writing(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            mdir = tmp_path / "model"
            self._create_mini_model(mdir, with_bigrams=True)
            orig_bigrams = (mdir / "bigrams.tsv.gz").read_bytes()
            orig_unigrams = (mdir / "unigrams.tsv.gz").read_bytes()
            orig_manifest = (mdir / "manifest.json").read_bytes()

            # Provide valid required CLI flags (--freq-tsv, --out-dir) so argparse succeeds and
            # reaches build_model's own pre-write validation!
            dummy_freq = tmp_path / "freq.tsv"
            dummy_freq.write_text("привет\t1000\n", encoding="utf-8")
            missing_bi = tmp_path / "does_not_exist_bigrams.tsv"

            p = subprocess.run(
                [
                    sys.executable,
                    str(BUILD_MODEL),
                    "--freq-tsv",
                    str(dummy_freq),
                    "--bigrams-tsv",
                    str(missing_bi),
                    "--out-dir",
                    str(mdir),
                ],
                capture_output=True,
                text=True,
            )
            self.assertEqual(p.returncode, 1, f"expected returncode=1 from pre-write check, got {p.returncode}: {p.stderr}")
            self.assertIn("[build_model] FAIL: --bigrams-tsv not found:", p.stderr)
            self.assertIn(str(missing_bi), p.stderr)
            self.assertNotIn("unrecognized arguments", p.stderr)
            self.assertEqual((mdir / "bigrams.tsv.gz").read_bytes(), orig_bigrams)
            self.assertEqual((mdir / "unigrams.tsv.gz").read_bytes(), orig_unigrams)
            self.assertEqual((mdir / "manifest.json").read_bytes(), orig_manifest)

            # Explicit --engine-min-version=0.1.0 with an existing --bigrams-tsv must also fail before OpenCorpora/writes!
            dummy_bi = tmp_path / "bi.tsv"
            dummy_bi.write_text("привет\tмир\t100\n", encoding="utf-8")
            p_ver = subprocess.run(
                [
                    sys.executable,
                    str(BUILD_MODEL),
                    "--freq-tsv",
                    str(dummy_freq),
                    "--bigrams-tsv",
                    str(dummy_bi),
                    "--engine-min-version",
                    "0.1.0",
                    "--out-dir",
                    str(mdir),
                ],
                capture_output=True,
                text=True,
            )
            self.assertEqual(p_ver.returncode, 1, f"expected returncode=1 for downgraded engine_min_version, got {p_ver.returncode}: {p_ver.stderr}")
            self.assertIn("--engine-min-version", p_ver.stderr)
            self.assertEqual((mdir / "manifest.json").read_bytes(), orig_manifest)

    def test_publish_staged_model_rollback_preserves_loadable_model_and_license(self) -> None:
        build_mod = _load_build_model_module()
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            out_dir = tmp_path / "model"
            self._create_mini_model(out_dir, with_bigrams=True, word="старое")
            (out_dir / "LICENSE").write_text("CC-BY-SA-3.0\n", encoding="utf-8")
            orig_manifest = (out_dir / "manifest.json").read_bytes()
            orig_unigrams = (out_dir / "unigrams.tsv.gz").read_bytes()

            # Stage a new valid model bundle in sibling dir
            stage_dir = tmp_path / ".model.stage_test"
            self._create_mini_model(stage_dir, with_bigrams=True, word="новое")

            # 1. Simulate a failure on the second rename (stage_dir -> out_dir):
            #    out_dir MUST roll back intact with original SHA-256 and pass --check!
            calls = {"n": 0}

            def failing_second_rename(src, dst):
                calls["n"] += 1
                if calls["n"] == 2:
                    raise OSError("simulated interruption during publish")
                os.rename(src, dst)

            with self.assertRaises(OSError):
                build_mod.publish_staged_model(stage_dir, out_dir, rename_fn=failing_second_rename)

            self.assertEqual((out_dir / "manifest.json").read_bytes(), orig_manifest)
            self.assertEqual((out_dir / "unigrams.tsv.gz").read_bytes(), orig_unigrams)
            self.assertTrue((out_dir / "LICENSE").is_file())
            p_old_ok = subprocess.run(
                [sys.executable, str(UPDATE_MANIFEST), "--model-dir", str(out_dir), "--check"],
                capture_output=True,
                text=True,
            )
            self.assertEqual(p_old_ok.returncode, 0, f"rolled-back model failed --check: {p_old_ok.stderr}")

            # 2. Successful publish swaps the entire bundle atomically AND preserves LICENSE!
            build_mod.publish_staged_model(stage_dir, out_dir)
            self.assertNotEqual((out_dir / "unigrams.tsv.gz").read_bytes(), orig_unigrams)
            self.assertTrue((out_dir / "LICENSE").is_file())
            self.assertEqual((out_dir / "LICENSE").read_text(encoding="utf-8"), "CC-BY-SA-3.0\n")
            p_new_ok = subprocess.run(
                [sys.executable, str(UPDATE_MANIFEST), "--model-dir", str(out_dir), "--check"],
                capture_output=True,
                text=True,
            )
            self.assertEqual(p_new_ok.returncode, 0, f"published model failed --check: {p_new_ok.stderr}")


if __name__ == "__main__":
    unittest.main()
