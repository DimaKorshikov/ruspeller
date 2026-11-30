import gzip
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
UPDATE_MANIFEST = ROOT / "tools" / "update_manifest.py"
BUILD_MODEL = ROOT / "tools" / "build_model.py"


class TestManifestAndModelTools(unittest.TestCase):
    def _create_mini_model(self, model_dir: Path, with_bigrams: bool = True) -> None:
        model_dir.mkdir(parents=True, exist_ok=True)
        with gzip.open(model_dir / "unigrams.tsv.gz", "wt", encoding="utf-8") as f:
            f.write("# word\tfreq\n")
            f.write("привет\t1000\n")
            f.write("мир\t900\n")
        with gzip.open(model_dir / "valid_words.fc.gz", "wt", encoding="utf-8") as f:
            f.write("# prefix_len\tsuffix\n")
            f.write("0\tмир\n")
            f.write("0\tпривет\n")
        if with_bigrams:
            with gzip.open(model_dir / "bigrams.tsv.gz", "wt", encoding="utf-8") as f:
                f.write("# w1\tw2\tfreq\n")
                f.write("привет\tмир\t500\n")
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

    def test_update_manifest_preserves_versions_and_enforces_engine_min_for_bigrams(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            mdir = Path(tmp) / "model"
            self._create_mini_model(mdir, with_bigrams=True)

            # Initial manifest generation with explicit v0.2.0 versions
            p1 = subprocess.run(
                [
                    sys.executable,
                    str(UPDATE_MANIFEST),
                    "--model-dir",
                    str(mdir),
                    "--model-version",
                    "2026.11.9",
                    "--engine-min-version",
                    "0.2.0",
                ],
                capture_output=True,
                text=True,
            )
            self.assertEqual(p1.returncode, 0, f"initial update_manifest failed: {p1.stderr}")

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

            # Tampering manifest.json directly to engine_min_version=0.1.0 MUST be caught by --check!
            manifest["engine_min_version"] = "0.1.0"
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
                "--check must fail when manifest has bigrams with engine_min_version=0.1.0",
            )

    def test_build_model_missing_bigrams_fails_without_deleting_existing_files(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            mdir = tmp_path / "model"
            self._create_mini_model(mdir, with_bigrams=True)
            orig_bigrams = (mdir / "bigrams.tsv.gz").read_bytes()
            orig_unigrams = (mdir / "unigrams.tsv.gz").read_bytes()

            # Create dummy OpenCorpora file so only --bigrams-tsv is missing
            dummy_oc = tmp_path / "oc.txt"
            dummy_oc.write_text("1\nПРИВЕТ\tNOUN,inan,masc sing,nomn\n\n", encoding="utf-8")
            missing_bi = tmp_path / "does_not_exist_bigrams.tsv"

            p = subprocess.run(
                [
                    sys.executable,
                    str(BUILD_MODEL),
                    "--opencorpora",
                    str(dummy_oc),
                    "--bigrams-tsv",
                    str(missing_bi),
                    "--out-dir",
                    str(mdir),
                ],
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(p.returncode, 0, "build_model must fail when explicit --bigrams-tsv is missing")
            self.assertTrue((mdir / "bigrams.tsv.gz").exists(), "existing bigrams.tsv.gz must NOT be deleted on failed build")
            self.assertEqual((mdir / "bigrams.tsv.gz").read_bytes(), orig_bigrams)
            self.assertEqual((mdir / "unigrams.tsv.gz").read_bytes(), orig_unigrams)


if __name__ == "__main__":
    unittest.main()
