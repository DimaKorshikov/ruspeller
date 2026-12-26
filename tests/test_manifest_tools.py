import errno
import gzip
import importlib.util
import json
import os
import stat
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
        prov = {
            "code_license": "MIT",
            "model_data_license": "CC-BY-SA-3.0",
            "file_licenses": file_licenses,
        }
        m = update_manifest.build_manifest(
            model_dir,
            model_version="2026.11.9",
            engine_min_version="0.2.0" if with_bigrams else "0.1.0",
            provenance=prov,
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

            # Tampering manifest.json directly to invalid/downgraded versions MUST be caught by --check!
            for bad_ver in ("0.1.0", "0.2.0-rc.1", "0.02.0", "0.\u0662.0", "0.2.0-", "0.2.0-01"):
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

            # Direct calls to build_manifest (used by build_model.py too) must match Go parseSemVerStrict:
            # ASCII digits only, no leading zeros, prerelease < release, arbitrary-length numeric ordering.
            for bad_ver in (
                "0.1.0",
                "0.2.0-rc.1",
                "0.02.0",
                "0.2.0+",
                " 0.2.0",
                "0.\u0662.0",               # Arabic-Indic digit two (must NOT be accepted as ASCII digit)
                "0.2.0-0\u0661",            # non-ASCII digit in prerelease
                "0.2.0+ok\n.next",          # embedded LF inside build metadata
                "0.2.0-rc\n.1",             # embedded LF inside prerelease
            ):
                with self.assertRaises(ValueError, msg=f"build_manifest should reject {bad_ver!r}"):
                    update_manifest.build_manifest(mdir, engine_min_version=bad_ver)

            # Valid SemVer with build metadata and arbitrary-length numeric components MUST succeed
            m = update_manifest.build_manifest(mdir, engine_min_version="0.2.0+build.1")
            self.assertEqual(m["engine_min_version"], "0.2.0+build.1")
            self.assertEqual(update_manifest.compare_semver("0.2.0-rc.1", "0.2.0"), -1)
            self.assertEqual(update_manifest.compare_semver("0.2.0+meta", "0.2.0"), 0)
            self.assertEqual(update_manifest.compare_semver("2147483648.0.0", "2147483647.9.9"), 1)
            huge_a = "0.2.0-" + ("9" * 4999) + "8"
            huge_b = "0.2.0-" + ("9" * 5000)
            self.assertEqual(update_manifest.compare_semver(huge_a, huge_b), -1)

    def test_build_model_missing_bigrams_and_bad_engine_min_fail_before_writing(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            mdir = tmp_path / "model"
            self._create_mini_model(mdir, with_bigrams=True)
            orig_bigrams = (mdir / "bigrams.tsv.gz").read_bytes()
            orig_unigrams = (mdir / "unigrams.tsv.gz").read_bytes()
            orig_manifest = (mdir / "manifest.json").read_bytes()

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

            # Explicit --engine-min-version=0.1.0 with an existing --bigrams-tsv must fail before writes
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

    def test_publish_atomic_exchange_preserves_mode_whitelist_and_zero_missing_window(self) -> None:
        build_mod = _load_build_model_module()
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            out_dir = tmp_path / "model"
            self._create_mini_model(out_dir, with_bigrams=True, word="старое")
            (out_dir / "LICENSE").write_text("CC-BY-SA-3.0\n", encoding="utf-8")
            (out_dir / "whitelist.tsv").write_text("бренда\nбрендб\n", encoding="utf-8")
            (out_dir / ".gitignore").write_text("*.tmp\n", encoding="utf-8")
            os.chmod(out_dir, 0o775)
            expected_mode = stat.S_IMODE(out_dir.stat().st_mode)

            # Stage a new bundle (mkdtemp creates 0o700 by default!)
            stage_dir = Path(tempfile.mkdtemp(prefix=".model.stage_", dir=str(tmp_path)))
            self.assertEqual(stat.S_IMODE(stage_dir.stat().st_mode), 0o700)
            self._create_mini_model(stage_dir, with_bigrams=True, word="новое")

            # Prepare extras BEFORE building manifest so whitelist.tsv is covered by manifest.json!
            extra_lic = build_mod.prepare_stage_extras(stage_dir, out_dir)
            self.assertIn("whitelist.tsv", extra_lic)
            prov = {
                "code_license": "MIT",
                "model_data_license": "CC-BY-SA-3.0",
                "file_licenses": {
                    "unigrams.tsv.gz": "CC-BY-SA-3.0",
                    "valid_words.fc.gz": "CC-BY-SA-3.0",
                    "bigrams.tsv.gz": "CC-BY-SA-3.0",
                    **extra_lic,
                },
            }
            new_man = update_manifest.build_manifest(
                stage_dir,
                model_version="2026.11.10",
                engine_min_version="0.2.0",
                provenance=prov,
            )
            (stage_dir / "manifest.json").write_text(
                json.dumps(new_man, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
            )

            orig_unigrams = (out_dir / "unigrams.tsv.gz").read_bytes()

            # 1. If exchange fails BEFORE kernel swap (e.g. EACCES/IO error), out_dir is untouched & valid!
            def failing_exchange(_a, _b):
                raise OSError(errno.EIO, "simulated pre-swap I/O failure")

            with self.assertRaises(OSError):
                build_mod.publish_staged_model(stage_dir, out_dir, exchange_fn=failing_exchange)
            self.assertEqual((out_dir / "unigrams.tsv.gz").read_bytes(), orig_unigrams)

            # 2. When atomic RENAME_EXCHANGE is unavailable (ENOSYS on macOS/unsupported FS), publish MUST
            #    fail loudly BEFORE touching out_dir (zero renames), keeping the existing model intact & valid!
            cur_man = (out_dir / "manifest.json").read_bytes()

            def unsupported_exchange(_a, _b):
                raise OSError(errno.ENOSYS, "no renameat2")

            def forbidden_rename(_src, _dst):
                raise AssertionError("publish_staged_model must NOT fall back to non-atomic os.rename")

            with self.assertRaises(OSError) as ctx:
                build_mod.publish_staged_model(
                    stage_dir, out_dir, exchange_fn=unsupported_exchange, rename_fn=forbidden_rename
                )
            self.assertIn("RENAME_EXCHANGE", str(ctx.exception))
            self.assertEqual((out_dir / "manifest.json").read_bytes(), cur_man)
            self.assertEqual((out_dir / "unigrams.tsv.gz").read_bytes(), orig_unigrams)

            # 3. On Linux with RENAME_EXCHANGE support, real publish uses single-syscall atomic exchange,
            #    preserves directory mode (0o775), LICENSE, hidden .gitignore, and manifest-covered whitelist.tsv!
            if not sys.platform.startswith("linux"):
                self.skipTest("live renameat2(RENAME_EXCHANGE) verification requires Linux")
            try:
                mode_used = build_mod.publish_staged_model(stage_dir, out_dir)
            except OSError as exc:
                if exc.errno in (errno.ENOSYS, errno.EINVAL, errno.EOPNOTSUPP):
                    self.skipTest(f"filesystem does not support RENAME_EXCHANGE: {exc}")
                raise
            self.assertEqual(mode_used, "rename_exchange")

            # Target permissions MUST match original out_dir (not mkdtemp's 0o700!)
            self.assertEqual(stat.S_IMODE(out_dir.stat().st_mode), expected_mode)
            # LICENSE, user hidden files (.gitignore), and user whitelist.tsv MUST be preserved
            # AND whitelist.tsv MUST be covered by manifest.json!
            self.assertTrue((out_dir / "LICENSE").is_file())
            self.assertTrue((out_dir / ".gitignore").is_file())
            self.assertEqual((out_dir / ".gitignore").read_text(encoding="utf-8"), "*.tmp\n")
            self.assertTrue((out_dir / "whitelist.tsv").is_file())
            published_man = json.loads((out_dir / "manifest.json").read_text(encoding="utf-8"))
            self.assertEqual(published_man["files"].get("whitelist"), "whitelist.tsv")
            self.assertEqual(published_man["counts"].get("whitelist"), 2)
            self.assertIn("whitelist.tsv", published_man["sha256"])

            # Full manifest --check on published bundle MUST pass!
            p_new_ok = subprocess.run(
                [sys.executable, str(UPDATE_MANIFEST), "--model-dir", str(out_dir), "--check"],
                capture_output=True,
                text=True,
            )
            self.assertEqual(p_new_ok.returncode, 0, f"published model with whitelist failed --check: {p_new_ok.stderr}")

    def test_collect_declinable_opencorpora_abbrs(self) -> None:
        build_mod = _load_build_model_module()

        class FakeTag:
            def __init__(self, text: str, case: str | None = None, number: str | None = None) -> None:
                self._text = text
                self.case = case
                self.number = number

            def __str__(self) -> str:
                return self._text

        class FakeForm:
            def __init__(self, word: str, tag: FakeTag) -> None:
                self.word = word
                self.tag = tag

        class FakeParse:
            def __init__(self, normal_form: str, tag: FakeTag, lexeme: list[FakeForm], is_known: bool = True) -> None:
                self.normal_form = normal_form
                self.tag = tag
                self.lexeme = lexeme
                self.is_known = is_known

        class FakeMorph:
            def __init__(self, mapping: dict[str, list[FakeParse]]) -> None:
                self._mapping = mapping

            def parse(self, word: str) -> list[FakeParse]:
                return self._mapping.get(word, [])

        fake = FakeMorph(
            {
                # Valid declinable NOUN,Abbr with distinct surfaces & (case, number) pairs + one Erro form excluded
                "вуз": [
                    FakeParse(
                        "вуз",
                        FakeTag("NOUN,inan,masc,Abbr sing,nomn", "nomn", "sing"),
                        [
                            FakeForm("вуз", FakeTag("NOUN,inan,masc,Abbr sing,nomn", "nomn", "sing")),
                            FakeForm("вуза", FakeTag("NOUN,inan,masc,Abbr sing,gent", "gent", "sing")),
                            FakeForm("вузов", FakeTag("NOUN,inan,masc,Abbr plur,gent", "gent", "plur")),
                            FakeForm("вузаф", FakeTag("NOUN,inan,masc,Abbr,Erro plur,gent", "gent", "plur")),
                            FakeForm("вузз", FakeTag("NOUN,inan,masc,Abbr,Dist sing,nomn", "nomn", "sing")),
                        ],
                    )
                ],
                # Invariable Fixd NOUN,Abbr: rejected
                "сша": [
                    FakeParse(
                        "сша",
                        FakeTag("NOUN,inan,Fixd,Abbr plur,nomn", "nomn", "plur"),
                        [
                            FakeForm("сша", FakeTag("NOUN,inan,Fixd,Abbr plur,nomn", "nomn", "plur")),
                            FakeForm("сша", FakeTag("NOUN,inan,Fixd,Abbr plur,gent", "gent", "plur")),
                        ],
                    )
                ],
                # Multiple case/number tags on ONE identical surface form (no Fixd tag): MUST still be rejected
                "мрот": [
                    FakeParse(
                        "мрот",
                        FakeTag("NOUN,inan,masc,Abbr sing,nomn", "nomn", "sing"),
                        [
                            FakeForm("мрот", FakeTag("NOUN,inan,masc,Abbr sing,nomn", "nomn", "sing")),
                            FakeForm("мрот", FakeTag("NOUN,inan,masc,Abbr sing,accs", "accs", "sing")),
                        ],
                    )
                ],
                # Predicted (unknown) parse: MUST be rejected
                "фейк": [
                    FakeParse(
                        "фейк",
                        FakeTag("NOUN,inan,masc,Abbr sing,nomn", "nomn", "sing"),
                        [
                            FakeForm("фейк", FakeTag("NOUN,inan,masc,Abbr sing,nomn", "nomn", "sing")),
                            FakeForm("фейков", FakeTag("NOUN,inan,masc,Abbr plur,gent", "gent", "plur")),
                        ],
                        is_known=False,
                    )
                ],
                # Dist parse: MUST be rejected
                "закс": [
                    FakeParse(
                        "закс",
                        FakeTag("NOUN,inan,masc,Abbr,Dist sing,nomn", "nomn", "sing"),
                        [
                            FakeForm("закс", FakeTag("NOUN,inan,masc,Abbr,Dist sing,nomn", "nomn", "sing")),
                            FakeForm("закса", FakeTag("NOUN,inan,masc,Abbr,Dist sing,gent", "gent", "sing")),
                        ],
                    )
                ],
            }
        )
        got = build_mod.collect_declinable_opencorpora_abbrs(
            fake, ("вуз", "сша", "мрот", "фейк", "закс")
        )
        self.assertEqual(got, {"вуз", "вуза", "вузов"})

        # Overlap guarantee: even if a strict declinable NOUN,Abbr form ("вузов") ALSO appears
        # in --modern-words-tsv AND has high corpus frequency, partition_model_layers MUST keep
        # it strictly in Layer 2 valid_words and NEVER promote it into Layer 1 unigrams.
        uni_out, val_out, _ = build_mod.partition_model_layers(
            primary_raw={"вузов": 50000, "привет": 10000, "мир": 5000, "промпт": 4000},
            oc_clean={"привет", "мир"},
            oc_hyph=set(),
            oc_decl_abbr={"вуз", "вуза", "вузов"},
            modern_words={"вузов", "промпт"},
            builtin_abbrevs={"вуз"},
            builtin_tech_floors={},
            blacklist=set(),
            max_unigrams=10,
            min_valid_count=2,
        )
        uni_names = {w for w, _ in uni_out}
        val_names = set(val_out)
        self.assertNotIn("вузов", uni_names)
        self.assertIn("вузов", val_names)
        self.assertIn("вуза", val_names)
        self.assertIn("промпт", uni_names)
        self.assertTrue(uni_names.isdisjoint(val_names))

        # Verify shipped Layer 1 unigrams do NOT include Layer-2-only protective entries
        with gzip.open(ROOT / "model" / "unigrams.tsv.gz", "rt", encoding="utf-8") as f:
            uni_words = {line.split("\t", 1)[0] for line in f if line and not line.startswith("#")}
        for protected_only in ("вузов", "загсов", "гостов", "берцы", "крабики", "топпинг", "втирка", "мультиметра", "продакт"):
            self.assertNotIn(
                protected_only,
                uni_words,
                f"Layer-2-only form {protected_only!r} must NOT enter Layer 1 SymSpell unigrams",
            )

    def test_strict_layer2_surnames_never_enter_unigrams(self) -> None:
        build_mod = _load_build_model_module()
        strict_set = set(build_mod.STRICT_LAYER2_SURNAMES)
        for required in (
            "турлов", "турлова", "турлову", "турловым", "турлове",
            "бернем", "бернема", "бернему", "бернемом", "бернеме",
        ):
            self.assertIn(required, strict_set)

        # Even when a protected surname overlaps with modern_words or oc_clean with high corpus
        # frequency and max_unigrams=1, partition_model_layers MUST exclude it from Layer 1
        # and emit it strictly into Layer 2 valid_words.
        uni_out, val_out, _ = build_mod.partition_model_layers(
            primary_raw={"бернем": 315, "турлов": 68},
            oc_clean={"турлов"},
            oc_hyph=set(),
            oc_decl_abbr=set(),
            modern_words={"бернем"},
            builtin_abbrevs={"бернем", "турлов"},
            builtin_tech_floors={},
            blacklist=set(),
            strict_layer2_forms=strict_set,
            max_unigrams=1,
            min_valid_count=2,
        )
        self.assertEqual(uni_out, [])
        val_names = set(val_out)
        self.assertIn("бернем", val_names)
        self.assertIn("турлов", val_names)

        # Verify all STRICT_LAYER2_SURNAMES forms in shipped model/ are strictly Layer 2 only
        # (streaming valid_words.fc.gz to avoid retaining all ~3M forms in memory).
        with gzip.open(ROOT / "model" / "unigrams.tsv.gz", "rt", encoding="utf-8") as f:
            shipped_uni_hits = {
                w
                for line in f
                if line and not line.startswith("#")
                for w in (line.split("\t", 1)[0],)
                if w in strict_set
            }
        found_val: set[str] = set()
        prev = ""
        with gzip.open(ROOT / "model" / "valid_words.fc.gz", "rt", encoding="utf-8") as f:
            for line in f:
                s = line.rstrip("\n")
                if not s or s.startswith("#"):
                    continue
                idx = 0
                while idx < len(s) and "0" <= s[idx] <= "9":
                    idx += 1
                w = prev[: int(s[:idx])] + s[idx:]
                if w in strict_set:
                    found_val.add(w)
                prev = w
        self.assertEqual(shipped_uni_hits, set(), f"strict Layer-2 surnames leaked into Layer 1: {sorted(shipped_uni_hits)}")
        self.assertEqual(found_val, strict_set, f"missing strict Layer-2 surnames in valid_words.fc.gz: {sorted(strict_set - found_val)}")

    def test_strict_layer2_v055_paradigms_and_names_never_enter_unigrams(self) -> None:
        spec = importlib.util.spec_from_file_location("build_model_mod_v055", ROOT / "tools" / "build_model.py")
        build_mod = importlib.util.module_from_spec(spec)
        assert spec and spec.loader
        spec.loader.exec_module(build_mod)

        strict_all = set(build_mod.STRICT_LAYER2_ALL)
        expected_v055 = {
            "блэкауту", "блэкаутом", "блэкауте",
            "блэкауты", "блэкаутов", "блэкаутам", "блэкаутами", "блэкаутах",
            "безвиз", "безвиза", "безвизу", "безвизом", "безвизе",
            "безвизы", "безвизов", "безвизам", "безвизами", "безвизах",
            "умеров", "умерова", "умерову", "умеровым", "умерове",
            "гади",
        }
        self.assertTrue(expected_v055.issubset(strict_all), f"missing v0.5.5 strict Layer-2 forms: {sorted(expected_v055 - strict_all)}")
        # Base Layer-1 forms of блэкаут must remain eligible for unigrams.
        self.assertNotIn("блэкаут", strict_all)
        self.assertNotIn("блэкаута", strict_all)

        # Even under extreme corpus frequency and overlap with BOTH modern_words and oc_clean,
        # strict_layer2_forms MUST stay exclusively in Layer 2 valid_words while блэкаут/блэкаута enter Layer 1.
        primary = {w: 100000 for w in expected_v055 | {"блэкаут", "блэкаута"}}
        uni_out, val_out, _ = build_mod.partition_model_layers(
            primary_raw=primary,
            oc_clean=set(primary.keys()),
            oc_hyph=set(),
            oc_decl_abbr=set(),
            modern_words=set(primary.keys()),
            builtin_abbrevs=set(primary.keys()),
            builtin_tech_floors={"блэкаут": 330, "блэкаута": 120},
            blacklist=set(),
            strict_layer2_forms=strict_all,
            max_unigrams=50,
            min_valid_count=2,
        )
        uni_words = {w for w, _ in uni_out}
        val_words = set(val_out)
        self.assertEqual(uni_words, {"блэкаут", "блэкаута"})
        self.assertTrue(expected_v055.issubset(val_words))
        self.assertEqual(uni_words & strict_all, set())

        # Verify every form in STRICT_LAYER2_ALL stays strictly in shipped Layer 2 valid_words.fc.gz.
        with gzip.open(ROOT / "model" / "unigrams.tsv.gz", "rt", encoding="utf-8") as f:
            shipped_uni_all = {line.split("\t", 1)[0] for line in f if line and not line.startswith("#")}
        self.assertEqual(shipped_uni_all & strict_all, set())
        self.assertIn("блэкаут", shipped_uni_all)
        self.assertIn("блэкаута", shipped_uni_all)

        found_val: set[str] = set()
        prev = ""
        with gzip.open(ROOT / "model" / "valid_words.fc.gz", "rt", encoding="utf-8") as f:
            for line in f:
                s = line.rstrip("\n")
                if not s or s.startswith("#"):
                    continue
                idx = 0
                while idx < len(s) and "0" <= s[idx] <= "9":
                    idx += 1
                w = prev[: int(s[:idx])] + s[idx:]
                if w in strict_all:
                    found_val.add(w)
                prev = w
        self.assertEqual(found_val, strict_all, f"missing STRICT_LAYER2_ALL forms in valid_words.fc.gz: {sorted(strict_all - found_val)}")

    def test_strict_layer2_v056_paradigms_and_names_never_enter_unigrams(self) -> None:
        spec = importlib.util.spec_from_file_location("build_model_mod_v056", ROOT / "tools" / "build_model.py")
        build_mod = importlib.util.module_from_spec(spec)
        assert spec and spec.loader
        spec.loader.exec_module(build_mod)

        strict_all = set(build_mod.STRICT_LAYER2_ALL)
        expected_v056 = {
            # алабай* (10)
            "алабай", "алабая", "алабаю", "алабаем", "алабае",
            "алабаи", "алабаев", "алабаям", "алабаями", "алабаях",
            # правозащита* (6)
            "правозащита", "правозащиты", "правозащите", "правозащиту", "правозащитой", "правозащитою",
            # положенец* (10)
            "положенец", "положенца", "положенцу", "положенцем", "положенце",
            "положенцы", "положенцев", "положенцам", "положенцами", "положенцах",
            # инвестрешение* (9)
            "инвестрешение", "инвестрешения", "инвестрешению", "инвестрешением", "инвестрешении",
            "инвестрешений", "инвестрешениям", "инвестрешениями", "инвестрешениях",
            # инвестпрограмма* (10)
            "инвестпрограмма", "инвестпрограммы", "инвестпрограмме", "инвестпрограмму", "инвестпрограммой", "инвестпрограммою",
            "инвестпрограмм", "инвестпрограммам", "инвестпрограммами", "инвестпрограммах",
            # инвесткомпания* (9)
            "инвесткомпания", "инвесткомпании", "инвесткомпанию", "инвесткомпанией", "инвесткомпаниею",
            "инвесткомпаний", "инвесткомпаниям", "инвесткомпаниями", "инвесткомпаниях",
            # инвестфонд* (10)
            "инвестфонд", "инвестфонда", "инвестфонду", "инвестфондом", "инвестфонде",
            "инвестфонды", "инвестфондов", "инвестфондам", "инвестфондами", "инвестфондах",
            # инвестклимат* (5)
            "инвестклимат", "инвестклимата", "инвестклимату", "инвестклиматом", "инвестклимате",
            # инвестбанк* (10)
            "инвестбанк", "инвестбанка", "инвестбанку", "инвестбанком", "инвестбанке",
            "инвестбанки", "инвестбанков", "инвестбанкам", "инвестбанками", "инвестбанках",
            # инвестпортфель* (10)
            "инвестпортфель", "инвестпортфеля", "инвестпортфелю", "инвестпортфелем", "инвестпортфеле",
            "инвестпортфели", "инвестпортфелей", "инвестпортфелям", "инвестпортфелями", "инвестпортфелях",
            # Public surnames (6)
            "беглов", "беглова", "беглову", "бегловым", "беглове",
            "кличко",
        }
        self.assertEqual(len(expected_v056), 95)
        self.assertTrue(expected_v056.issubset(strict_all), f"missing v0.5.6 strict Layer-2 forms: {sorted(expected_v056 - strict_all)}")
        # Even at frequency 100,000 overlapping with oc_clean and modern_words, none of the 95 forms enter Layer 1.
        primary = {w: 100000 for w in expected_v056}
        uni_out, val_out, _ = build_mod.partition_model_layers(
            primary_raw=primary,
            oc_clean=set(primary.keys()),
            oc_hyph=set(),
            oc_decl_abbr=set(),
            modern_words=set(primary.keys()),
            builtin_abbrevs=set(primary.keys()),
            builtin_tech_floors={},
            blacklist=set(),
            strict_layer2_forms=strict_all,
            max_unigrams=200,
            min_valid_count=2,
        )
        self.assertEqual(uni_out, [])
        self.assertTrue(expected_v056.issubset(set(val_out)))

    def test_strict_layer2_v057_paradigms_names_and_hyphenated_modern_sync(self) -> None:
        build_mod = _load_build_model_module()
        strict_all = set(build_mod.STRICT_LAYER2_ALL)
        expected_v057 = {
            # Public surnames & names (28)
            "лепс", "лепса", "лепсу", "лепсом", "лепсе",
            "роднина", "родниной", "родниною", "роднину", "роднине",
            "навка", "навки", "навке", "навку", "навкой", "навкою",
            "ямаль", "ямаля", "ямалю", "ямалем",
            "никола", "николы", "николе", "николу", "николой", "николою",
            "севен", "сикс",
            # Completed oblique tech forms (37)
            "электросамокату", "электросамокатом", "электросамокате", "электросамокатам", "электросамокатами", "электросамокатах",
            "паделе",
            "молду", "молде", "молдам", "молдами", "молдах",
            "кушону", "кушоном", "кушоне", "кушонов", "кушонам", "кушонами", "кушонах",
            "трегеру", "трегером", "трегере", "трегеров", "трегерам", "трегерами", "трегерах",
            "шопперу", "шоппером", "шоппере", "шопперам", "шопперами", "шопперах",
            "хелату", "хелате", "хелатам", "хелатами", "хелатах",
            # Curated everyday/media paradigms (64)
            "сверхдоход", "сверхдохода", "сверхдоходу", "сверхдоходом", "сверхдоходе",
            "сверхдоходы", "сверхдоходов", "сверхдоходам", "сверхдоходами", "сверхдоходах",
            "сбитие", "сбития", "сбитию", "сбитием", "сбитии", "сбитий", "сбитиям", "сбитиями", "сбитиях",
            "ответка", "ответки", "ответке", "ответку", "ответкой", "ответкою", "ответок", "ответкам", "ответками", "ответках",
            "хотелка", "хотелки", "хотелке", "хотелку", "хотелкой", "хотелкою", "хотелок", "хотелкам", "хотелками", "хотелках",
            "акита", "акиты", "аките", "акиту", "акитой", "акитою", "акит", "акитам", "акитами", "акитах",
            "условка", "условки", "условке", "условку", "условкой", "условкою", "условок", "условкам", "условками", "условках",
            "дубак", "дубака", "дубаку", "дубаком", "дубаке",
            # Attested -ннее comparatives (12)
            "востребованнее", "сбалансированнее", "выраженнее", "осмысленнее",
            "структурированнее", "расслабленнее", "распространеннее", "продуманнее",
            "взвешеннее", "уравновешеннее", "раскрепощеннее", "приземленнее",
        }
        self.assertEqual(len(expected_v057), 141)
        self.assertTrue(expected_v057.issubset(strict_all), f"missing v0.5.7 strict Layer-2 forms: {sorted(expected_v057 - strict_all)}")
        # Hyphenated forms loaded via load_word_set MUST also stay strictly out of Layer 1 unigrams.
        with tempfile.TemporaryDirectory() as tmp:
            tsv = Path(tmp) / "modern.tsv"
            tsv.write_text("кран-букса\nкран-буксы\nфлис\n", encoding="utf-8")
            loaded = build_mod.load_word_set(tsv)
            self.assertEqual(loaded, {"кран-букса", "кран-буксы", "флис"})
        primary = {w: 100000 for w in expected_v057 | {"кран-букса", "кран-буксы"}}
        uni_out, val_out, _ = build_mod.partition_model_layers(
            primary_raw=primary,
            oc_clean=set(primary.keys()),
            oc_hyph=set(),
            oc_decl_abbr=set(),
            modern_words=set(primary.keys()),
            builtin_abbrevs=set(primary.keys()),
            builtin_tech_floors={"кран-букса": 200},
            blacklist=set(),
            strict_layer2_forms=strict_all,
            max_unigrams=300,
            min_valid_count=2,
        )
        self.assertEqual(uni_out, [])
        self.assertTrue((expected_v057 | {"кран-букса", "кран-буксы"}).issubset(set(val_out)))

    def test_reuse_rivals_rejects_incomplete_or_missing_fingerprints(self) -> None:
        spec = importlib.util.spec_from_file_location("compare_models_mod", ROOT / "benchmarks" / "compare_models.py")
        cm = importlib.util.module_from_spec(spec)
        assert spec and spec.loader
        spec.loader.exec_module(cm)

        ds_hashes = {"ruspellru": "abc", "multidomain": "def"}
        prev = {
            "date": "2026-12-07",
            "evaluator_version": cm.EVALUATOR_VERSION,
            "dataset_sha256": ds_hashes,
            "models": [
                # Both previous and current lack dict_sha256 -> MUST NOT be reused
                {"key": "pyspellchecker", "status": "ok", "cache_fingerprint": {"package": "pyspellchecker==0.9.1"}},
                {"key": "autocorrect", "status": "ok", "cache_fingerprint": {"package": "autocorrect==2.6.1"}},
                # Legacy row with no cache_fingerprint -> MUST NOT be reused
                {"key": "hunspell_ru", "status": "ok"},
                # Complete matching fingerprint -> MAY be reused with measured_date preserved
                {"key": "symspell_ru50k", "status": "ok", "cache_fingerprint": {"package": "symspellpy==6.10.2", "dict_sha256": "deadbeef"}},
                # Complete non-matching fingerprint -> MUST NOT be reused
                {"key": "noop", "status": "ok", "cache_fingerprint": {"python": "3.11.0"}},
            ],
        }

        def fake_fp(key: str):
            return {
                "pyspellchecker": {"package": "pyspellchecker==0.9.1"},
                "autocorrect": {"package": "autocorrect==2.6.1"},
                "hunspell_ru": {"package": "spylls==0.1.7", "aff_sha256": "aa", "dic_sha256": "bb"},
                "symspell_ru50k": {"package": "symspellpy==6.10.2", "dict_sha256": "deadbeef"},
                "noop": {"python": "3.12.3"},
            }.get(key)

        reused = cm.select_reusable_rivals(prev, ds_hashes, fp_fn=fake_fp)
        self.assertEqual(set(reused.keys()), {"symspell_ru50k"})
        self.assertTrue(reused["symspell_ru50k"]["reused"])
        self.assertEqual(reused["symspell_ru50k"]["measured_date"], "2026-12-07")
        self.assertFalse(cm.is_complete_rival_fingerprint("pyspellchecker", {"package": "pyspellchecker==0.9.1"}))
        self.assertFalse(cm.is_complete_rival_fingerprint("autocorrect", {"package": "autocorrect==2.6.1"}))

        # Patch _package_file_sha256 to simulate missing dict file -> rival_cache_fingerprint returns None
        orig_hash = cm._package_file_sha256
        orig_ver = cm._dist_version
        try:
            cm._package_file_sha256 = lambda *a, **kw: ""
            cm._dist_version = lambda name: "1.0.0"
            self.assertIsNone(cm.rival_cache_fingerprint("pyspellchecker"))
            self.assertIsNone(cm.rival_cache_fingerprint("autocorrect"))
        finally:
            cm._package_file_sha256 = orig_hash
            cm._dist_version = orig_ver


if __name__ == "__main__":
    unittest.main()
