"""Comprehensive tests for the zero-dependency Python ctypes bindings (`python/ruspell`)."""
from __future__ import annotations

import gzip
import json
import multiprocessing
import os
import platform
import shutil
import subprocess
import sys
import tempfile
import unittest
from concurrent.futures import ProcessPoolExecutor
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
PY_DIR = ROOT / "python"
if str(PY_DIR) not in sys.path:
    sys.path.insert(0, str(PY_DIR))

import ruspell  # noqa: E402
from ruspell import (  # noqa: E402
    ABI_VERSION,
    MODEL_SCHEMA_VERSION,
    RuSpell,
    RuSpellError,
    RuSpellVersionError,
)
from ruspell._native import (  # noqa: E402
    MAX_C_INT,
    MAX_SINGLE_INPUT_BYTES,
    encode_framed_batch,
)
from ruspell.client import compare_semver, parse_semver_strict  # noqa: E402


def _spawn_worker_fix(args: tuple[str, str, str]) -> str:
    py_dir, model_dir, text = args
    if py_dir not in sys.path:
        sys.path.insert(0, py_dir)
    from ruspell import RuSpell as _RS

    with _RS(model_dir) as sp:
        return sp.fix(text)


class TestPythonBindings(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        lib = ruspell.find_shared_library()
        if lib is None:
            raise unittest.SkipTest("libruspell shared library not built; run `make build-lib` first")
        cls.sp = RuSpell(ROOT / "model", min_version="0.3.0", strict_version=True)

    @classmethod
    def tearDownClass(cls) -> None:
        if hasattr(cls, "sp"):
            cls.sp.close()

    def test_version_contract_and_metadata(self) -> None:
        self.assertEqual(self.sp.backend, "native")
        self.assertEqual(self.sp.abi_version, ABI_VERSION)
        self.assertEqual(self.sp.library_version, ruspell.__version__)
        self.assertEqual(self.sp.package_version, ruspell.__version__)
        expected_model_ver = json.loads((ROOT / "model" / "manifest.json").read_text(encoding="utf-8"))["model_version"]
        self.assertEqual(self.sp.model_version, expected_model_ver)
        info = self.sp.version_info()
        self.assertEqual(info["abi_version"], 1)
        self.assertEqual(info["model_schema_version"], MODEL_SCHEMA_VERSION)
        self.assertEqual(info["stats"]["unigrams"], 65000)
        self.assertEqual(info["stats"]["bigrams"], 500000)
        self.assertEqual(info["manifest"]["engine_min_version"], "0.2.0")
        self.assertEqual(len(info["fingerprint"]), 64)
        self.assertEqual(self.sp.fingerprint, info["fingerprint"])
        with self.sp.with_whitelist(["брендотест"]) as wl_sp:
            self.assertNotEqual(wl_sp.fingerprint, self.sp.fingerprint)

        with self.assertRaises(RuSpellVersionError):
            RuSpell(ROOT / "model", min_version="99.0.0")

    def test_layout_only_mode_without_model(self) -> None:
        with RuSpell("none") as thin:
            self.assertEqual(thin.stats()["unigrams"], 0)
            self.assertEqual(thin.fix_layout("ghbdtn vbh"), "привет мир")
            self.assertEqual(thin.fix_layout("руддщ цщкдв"), "hello world")
            self.assertEqual(thin.fix_layout("купить xiaomi bosch iphone"), "купить xiaomi bosch iphone")

    def test_fix_check_and_cross_language_coordinates(self) -> None:
        text = "🚀 Старт\nкупитьтелефон и в ме сте\nпозовите кого нибудь и 60 ват"
        res = self.sp.check(text)
        want = "🚀 Старт\nкупить телефон и вместе\nпозовите кого-нибудь и 60 ватт"
        self.assertTrue(res.changed)
        self.assertEqual(res.corrected, want)
        self.assertGreaterEqual(len(res.corrections), 4)

        raw_utf8 = text.encode("utf-8")
        raw_utf16 = text.encode("utf-16-le")
        for c in res.corrections:
            # 1. Unicode code point span (Python str indexing)
            self.assertEqual(text[c.pos : c.pos + c.len], c.word)
            # 2. UTF-8 byte span (Go/Rust/C indexing)
            self.assertEqual(raw_utf8[c.byte_start : c.byte_end].decode("utf-8"), c.word)
            # 3. UTF-16 code unit span (JS/WASM/C#/Java indexing)
            self.assertEqual(
                raw_utf16[c.utf16_pos * 2 : (c.utf16_pos + c.utf16_len) * 2].decode("utf-16-le"),
                c.word,
            )

        # Verify Safe real-word protection matches Go engine 1-for-1
        for clean in (
            "Пустая сума для хлеба висела на крюке.",
            "Старик оставил суму около печи.",
            "Мы знали, что технологи придут завтра.",
            "Я понял, что либо ты, либо я ошибаюсь",
        ):
            self.assertEqual(self.sp.fix(clean), clean)

        # Verify keyword-only option controls
        self.assertEqual(self.sp.fix("лампа 60 ват", by_words=True), "лампа 60 ват")
        self.assertEqual(self.sp.fix("купитьтелефон", disable_segmentation=True), "купитьтелефон")

    def test_embedded_nul_preservation_and_path_nul_rejection(self) -> None:
        s = "купитьтелефон\x00лампа 60 ват"
        self.assertEqual(self.sp.fix(s), "купить телефон\x00лампа 60 ватт")
        self.assertEqual(self.sp.fix_layout("ghbdtn\x00vbh"), "привет\x00мир")

        with self.assertRaises((RuSpellError, ValueError)):
            RuSpell("model\x00evil")

    def test_zero_copy_overlays_and_independent_lifecycle(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            wl_gz = tmp_path / "brands.tsv.gz"
            with gzip.open(wl_gz, "wt", encoding="utf-8") as f:
                f.write("# custom brands\nмакита\nсяоми\n")
            ov_tsv = tmp_path / "overrides.tsv"
            ov_tsv.write_text("# domain overrides\nушм\tболгарка\n", encoding="utf-8")

            base = RuSpell(ROOT / "model")
            c1 = base.with_whitelist_file(wl_gz)
            c2 = c1.with_overrides_file(ov_tsv)
            c3 = c2.with_whitelist(["абракадабрендик"]).with_overrides({"перф": "перфоратор"})

            # Closing parent/intermediate handles MUST NOT invalidate surviving zero-copy clones
            base.close()
            c1.close()
            c2.close()
            self.assertTrue(base.closed)
            with self.assertRaises(RuSpellError):
                base.fix("привет")

            try:
                self.assertEqual(
                    c3.fix("купить макита абракадабрендик ушм и перф"),
                    "купить макита абракадабрендик болгарка и перфоратор",
                )
            finally:
                c3.close()
                c3.close()  # idempotent double close

    def test_framed_batch_chunking_multiline_and_workers_parity(self) -> None:
        sample = [
            "ghbdtn vbh",
            "купитьтелефон\nвообщем незнаю",
            "привет\x00лампа 60 ват",
            "купить xiaomi bosch iphone",
            "",
            "в ме сте с кем нибудь",
            "драгоценный метал и камень",
        ] * 50  # 350 items (triggers Go parallel workers!)

        # Test generator input, small chunk_size, and workers=1 vs workers=4 exact parity
        out_w1 = self.sp.fix_batch((s for s in sample), chunk_size=17, workers=1)
        out_w4 = self.sp.fix_batch(sample, chunk_size=64, workers=4)
        self.assertEqual(len(out_w1), len(sample))
        self.assertEqual(out_w1, out_w4)
        self.assertEqual(out_w1[0], "привет мир")
        self.assertEqual(out_w1[1], "купить телефон\nв общем не знаю")
        self.assertEqual(out_w1[2], "привет\x00лампа 60 ватт")
        self.assertEqual(out_w1[3], "купить xiaomi bosch iphone")
        self.assertEqual(out_w1[4], "")
        self.assertEqual(out_w1[5], "вместе с кем-нибудь")
        self.assertEqual(out_w1[6], "драгоценный металл и камень")

        self.assertEqual(self.sp.fix_batch([]), [])
        self.assertEqual(
            self.sp.fix_layout_batch(["ghbdtn", "руддщ цщкдв", "xiaomi"], chunk_size=2, workers=2),
            ["привет", "hello world", "xiaomi"],
        )

    def test_fix_tsv_deterministic_and_same_file_guard(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            in_tsv = tmp_path / "in.tsv"
            out_w1 = tmp_path / "out_w1.tsv"
            out_w4 = tmp_path / "out_w4.tsv"
            rows = [
                f"{i:04d}\tкупитьтелефон и вообщем лампа 60 ват"
                if i % 2 == 0
                else f"{i:04d}\tкупить xiaomi bosch iphone"
                for i in range(120)
            ]
            in_tsv.write_text("\n".join(rows) + "\n", encoding="utf-8")

            r1 = self.sp.fix_tsv(in_tsv, out_w1, col=1, workers=1)
            r4 = self.sp.fix_tsv(in_tsv, out_w4, col=1, workers=4)
            self.assertEqual(r1, {"rows": 120, "changed": 60})
            self.assertEqual(r1, r4)
            self.assertEqual(out_w1.read_text(encoding="utf-8"), out_w4.read_text(encoding="utf-8"))

            # Refuses in-place overwrite (os.SameFile)
            with self.assertRaises(ValueError):
                self.sp.fix_tsv(in_tsv, in_tsv, col=1, workers=2)

    @unittest.skipUnless(hasattr(os, "fork"), "os.fork() is POSIX-only")
    def test_fork_after_load_raises_without_deadlock(self) -> None:
        script = f"""
import os, sys
sys.path.insert(0, {str(PY_DIR)!r})
from ruspell import RuSpell

sp = RuSpell({str(ROOT / "model")!r})
assert sp.fix("ghbdtn") == "привет"
pid = os.fork()
if pid == 0:
    try:
        sp.fix("купитьтелефон")
        os._exit(2)  # MUST NOT succeed after fork!
    except RuntimeError as exc:
        msg = str(exc)
        ok = ("fork" in msg.lower()) and ("spawn" in msg.lower())
        sp.close()  # MUST NOT deadlock in child!
        os._exit(0 if ok else 3)
else:
    _, status = os.waitpid(pid, 0)
    sp.close()
    code = os.waitstatus_to_exitcode(status)
    sys.exit(code)
"""
        proc = subprocess.run([sys.executable, "-c", script], capture_output=True, text=True, timeout=15)
        self.assertEqual(proc.returncode, 0, f"fork guard test failed: stdout={proc.stdout!r} stderr={proc.stderr!r}")

    def test_spawn_multiprocessing_works_cleanly(self) -> None:
        ctx = multiprocessing.get_context("spawn")
        tasks = [
            (str(PY_DIR), str(ROOT / "model"), "ghbdtn, купитьтелефон"),
            (str(PY_DIR), str(ROOT / "model"), "лампа 60 ват и ктото"),
        ]
        with ProcessPoolExecutor(max_workers=2, mp_context=ctx) as pool:
            res = list(pool.map(_spawn_worker_fix, tasks))
        self.assertEqual(res, ["привет, купить телефон", "лампа 60 ватт и кто-то"])

    def test_fingerprint_distinguishes_profiles_and_delimiter_overrides(self) -> None:
        with RuSpell(ROOT / "model", profile="balanced") as bal:
            self.assertEqual(bal.profile, "balanced")
            self.assertEqual(bal.version_info()["profile"], "balanced")
            self.assertNotEqual(bal.fingerprint, self.sp.fingerprint)
            with bal.with_whitelist(["брендотест"]) as bal_wl, self.sp.with_whitelist(["брендотест"]) as safe_wl:
                self.assertNotEqual(bal_wl.fingerprint, safe_wl.fingerprint)

        with self.sp.with_overrides({"слово": "один\nov:тест=два"}) as ov1, self.sp.with_overrides(
            {"слово": "один", "тест": "два"}
        ) as ov2:
            self.assertNotEqual(ov1.fingerprint, ov2.fingerprint)

    def test_semver_strict_precedence_and_prerelease_enforcement(self) -> None:
        ordered = [
            "0.3.0-alpha",
            "0.3.0-alpha.1",
            "0.3.0-alpha.beta",
            "0.3.0-beta",
            "0.3.0-beta.2",
            "0.3.0-beta.11",
            "0.3.0-rc.1",
            "0.3.0-rc.2",
            "0.3.0-rc.10",
            "0.3.0",
            "0.3.1",
        ]
        for i in range(len(ordered)):
            self.assertEqual(compare_semver(ordered[i], ordered[i]), 0)
            for j in range(i + 1, len(ordered)):
                self.assertEqual(compare_semver(ordered[i], ordered[j]), -1, f"{ordered[i]} < {ordered[j]}")
                self.assertEqual(compare_semver(ordered[j], ordered[i]), 1, f"{ordered[j]} > {ordered[i]}")

        self.assertEqual(compare_semver("0.3.0+build.1", "0.3.0+build.2"), 0)
        self.assertEqual(compare_semver("0.3.0+01", "0.3.0"), 0)
        # Arbitrary-length core and prerelease integers match Go without 32-bit or int-str-digits limits
        self.assertEqual(compare_semver("2147483648.0.0", "2147483647.9.9"), 1)
        huge_a = "0.3.0-" + ("9" * 4999) + "8"
        huge_b = "0.3.0-" + ("9" * 5000)
        self.assertEqual(compare_semver(huge_a, huge_b), -1)
        self.assertEqual(compare_semver(huge_b, "0.3.0"), -1)

        for bad in (
            "",
            " 0.3.0",
            "v0.3.0",
            "0.03.0",
            "0.3",
            "0.3.0-",
            "0.3.0+",
            "0.3.0-rc.01",
            "0.3.0-rc..1",
            "0.3.0+a..b",
            "0.3.0-ä",
        ):
            with self.assertRaises(ValueError, msg=f"expected ValueError for {bad!r}"):
                parse_semver_strict(bad)

        # Prerelease native library MUST NOT satisfy release min_version or strict_version
        pkg_ver = ruspell.__version__

        class _FakePreLib:
            abi_version = ABI_VERSION
            version = f"{pkg_ver}-rc.1"

        with self.assertRaises(RuSpellVersionError):
            RuSpell("none", min_version=pkg_ver, _native=_FakePreLib())  # type: ignore[arg-type]
        with self.assertRaises(RuSpellVersionError):
            RuSpell("none", strict_version=True, _native=_FakePreLib())  # type: ignore[arg-type]

        with RuSpell("none", min_version=f"{pkg_ver}-rc.1") as ok_pre:
            self.assertEqual(ok_pre.fix_layout("ghbdtn"), "привет")

    def test_fix_tsv_preserves_existing_output_on_late_error(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            in_bad = tmp_path / "late_bad_utf8.tsv"
            out_tsv = tmp_path / "existing_out.tsv"
            sentinel = "PREVIOUS_VALID_OUTPUT_LINE\n"
            out_tsv.write_text(sentinel, encoding="utf-8")

            good_lines = [f"{i:04d}\tкупитьтелефон\n".encode("utf-8") for i in range(100)]
            bad_line = b"0100\t\xff\xfeinvalid_utf8\n"
            in_bad.write_bytes(b"".join(good_lines) + bad_line)

            for w in (1, 4):
                with self.assertRaises(ValueError):
                    self.sp.fix_tsv(in_bad, out_tsv, col=1, workers=w)
                self.assertEqual(
                    out_tsv.read_text(encoding="utf-8"),
                    sentinel,
                    f"existing output was corrupted on failed fix_tsv (workers={w})",
                )
                leftovers = list(tmp_path.glob(".ruspell-tsv-*.tmp"))
                self.assertEqual(leftovers, [], f"temp file leaked after failed fix_tsv (workers={w})")

    @unittest.skipUnless(hasattr(os, "umask") and hasattr(os, "mkfifo"), "POSIX umask/mkfifo only")
    def test_fix_tsv_respects_umask_and_rejects_fifo(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            in_tsv = tmp_path / "in.tsv"
            in_tsv.write_text("1\tкупитьтелефон\n", encoding="utf-8")

            # 1. Subprocess with strict umask 0077: new output MUST NOT become world/group-readable
            out_077 = tmp_path / "out_077.tsv"
            out_022 = tmp_path / "out_022.tsv"
            script = f"""
import os, stat, sys
sys.path.insert(0, {str(PY_DIR)!r})
from ruspell import RuSpell

with RuSpell({str(ROOT / "model")!r}) as sp:
    os.umask(0o077)
    sp.fix_tsv({str(in_tsv)!r}, {str(out_077)!r}, col=1, workers=1)
    mode_077 = stat.S_IMODE(os.stat({str(out_077)!r}).st_mode)
    assert mode_077 == 0o600, f"expected 0600 under umask 0077, got {{oct(mode_077)}}"

    os.umask(0o022)
    sp.fix_tsv({str(in_tsv)!r}, {str(out_022)!r}, col=1, workers=2)
    mode_022 = stat.S_IMODE(os.stat({str(out_022)!r}).st_mode)
    assert mode_022 == 0o644, f"expected 0644 under umask 0022, got {{oct(mode_022)}}"
"""
            proc = subprocess.run([sys.executable, "-c", script], capture_output=True, text=True, timeout=30)
            self.assertEqual(proc.returncode, 0, f"umask test failed: stdout={proc.stdout!r} stderr={proc.stderr!r}")

            # 2. Existing FIFO target MUST be rejected and preserved intact
            fifo_path = tmp_path / "target.fifo"
            os.mkfifo(fifo_path)
            with self.assertRaises(ValueError):
                self.sp.fix_tsv(in_tsv, fifo_path, col=1, workers=1)
            import stat as _stat

            self.assertTrue(_stat.S_ISFIFO(os.lstat(fifo_path).st_mode), "FIFO was clobbered!")

            # 3. Deterministic concurrent permission tightening (0644 -> 0600) while fix_tsv is
            # blocked waiting for EOF on a POSIX FIFO input pipe MUST unconditionally abort with
            # OSError and preserve both the tightened 0600 mode and original file contents.
            import threading as _th
            import time as _time

            in_fifo = tmp_path / "in.fifo"
            os.mkfifo(in_fifo)
            race_out = tmp_path / "race_out.tsv"
            race_out.write_text("OLD_CONTENT\n", encoding="utf-8")
            os.chmod(race_out, 0o644)

            tightened = _th.Event()
            feeder_err: list[BaseException] = []

            def _feed_and_tighten() -> None:
                try:
                    # Opening FIFO for write blocks until fix_tsv opens it for read,
                    # then keeping it open holds fix_tsv deterministically before commitTemp.
                    with open(in_fifo, "w", encoding="utf-8") as wf:
                        wf.write("1\tкупитьтелефон и лампа 60 ват\n")
                        wf.flush()
                        deadline = _time.monotonic() + 5.0
                        while _time.monotonic() < deadline:
                            if list(tmp_path.glob(".ruspell-tsv-*.tmp")):
                                os.chmod(race_out, 0o600)
                                tightened.set()
                                break
                            _time.sleep(0.005)
                except BaseException as exc:  # pragma: no cover - defensive capture
                    feeder_err.append(exc)

            feeder = _th.Thread(target=_feed_and_tighten, daemon=True)
            feeder.start()
            try:
                with self.assertRaises(OSError):
                    self.sp.fix_tsv(in_fifo, race_out, col=1, workers=1)
            finally:
                # If fix_tsv ever failed before opening in_fifo, drain non-blocking so feeder exits cleanly.
                if feeder.is_alive():
                    try:
                        fd = os.open(in_fifo, os.O_RDONLY | os.O_NONBLOCK)
                        os.close(fd)
                    except OSError:
                        pass
                feeder.join(timeout=5)

            self.assertEqual(feeder_err, [], f"FIFO feeder thread failed: {feeder_err!r}")
            self.assertTrue(tightened.is_set(), "feeder did not observe temp file during fix_tsv")
            final_mode = _stat.S_IMODE(os.stat(race_out).st_mode)
            self.assertEqual(final_mode, 0o600, f"concurrent 0644->0600 tightening was reverted to {oct(final_mode)}")
            self.assertEqual(race_out.read_text(encoding="utf-8"), "OLD_CONTENT\n")
            self.assertEqual(list(tmp_path.glob(".ruspell-tsv-*.tmp")), [])

    def test_batch_and_tsv_boundary_checks(self) -> None:
        # workers <= 0 uses auto parallelism cleanly
        self.assertEqual(self.sp.fix_batch(["ghbdtn"], workers=-1), ["привет"])
        self.assertEqual(self.sp.fix_layout_batch(["ghbdtn"], workers=-5), ["привет"])
        with self.assertRaises(ValueError):
            self.sp.fix_batch(["a"], workers=257)
        with self.assertRaises(ValueError):
            self.sp.fix_tsv("in.tsv", "out.tsv", col=MAX_C_INT + 1)
        with self.assertRaises(ValueError):
            self.sp.fix_tsv("in.tsv", "out.tsv", col=-1)
        with self.assertRaises(ValueError):
            encode_framed_batch(["x" * (MAX_SINGLE_INPUT_BYTES + 1)])
        # Oversized declared count in tiny framed buffer MUST fail before allocating slice
        import ctypes as _ct
        import struct as _st

        lib = ruspell._native.get_native_lib()
        tiny_bad = _st.pack("<I", 2_000_000)
        out_p = _ct.c_void_p()
        out_n = _ct.c_size_t()
        rc = int(
            lib._lib.ruspell_fix_batch_framed(
                self.sp._handle, tiny_bad, len(tiny_bad), 0, 1, _ct.byref(out_p), _ct.byref(out_n)
            )
        )
        self.assertEqual(rc, ruspell._native.RUSPELL_ERR_INVALID_ARG)
        self.assertIsNone(out_p.value)

    def test_native_shared_library_hygiene_no_main_no_checkout_path(self) -> None:
        lib_path = ruspell.find_shared_library()
        self.assertIsNotNone(lib_path)
        assert lib_path is not None
        raw = lib_path.read_bytes()
        self.assertNotIn(str(ROOT).encode("utf-8"), raw, f"absolute repo path leaked into {lib_path}")
        self.assertNotIn(b"/home/", raw, f"/home/ build path leaked into {lib_path}")
        if platform.system() == "Linux" and shutil.which("nm"):
            proc = subprocess.run(
                ["nm", "-D", "--defined-only", str(lib_path)],
                capture_output=True,
                text=True,
                check=True,
            )
            exported_syms = {line.split()[-1] for line in proc.stdout.splitlines() if line.strip()}
            self.assertNotIn("main", exported_syms, f"unexpected 'main' symbol exported by {lib_path}")

    def test_v043_in_vocab_and_zero_harm(self) -> None:
        # 1. RuSpell.in_vocab on loaded model, normalization, OOV, empty, and whitelist overlay
        for w in (
            "фитинговых",
            "задвоить",
            "задвой",
            "задвойте",
            "задвоен",
            "задвоена",
            "задвоено",
            "задвоены",
            "акционный",
            "ритейлеры",
            "рейками",
            "визе",
            "слоёв",
            "грейса",
            "в",
        ):
            self.assertTrue(self.sp.in_vocab(w), f"expected in_vocab({w!r}) == True")
        for w in ("", "   ", "овочные", "квазибренд", "привет мир"):
            self.assertFalse(self.sp.in_vocab(w), f"expected in_vocab({w!r}) == False")
        with self.assertRaises(TypeError):
            self.sp.in_vocab(123)  # type: ignore[arg-type]

        with self.sp.with_whitelist(["квазибренд", "в ме сте", "привет мир", "a\0b"]) as wl:
            self.assertTrue(wl.in_vocab("КвазиБренд"))
            self.assertFalse(self.sp.in_vocab("квазибренд"))
            for bad in ("в ме сте", "привет мир", "a\0b"):
                self.assertFalse(wl.in_vocab(bad), f"multi-word/NUL {bad!r} must never be in_vocab")
            res_merge = wl.check("в ме сте")
            self.assertEqual(res_merge.corrected, "вместе")
            self.assertEqual(len(res_merge.corrections), 1)
            self.assertEqual(res_merge.corrections[0].kind, "merge")
            self.assertFalse(res_merge.corrections[0].in_vocab)

        with RuSpell("none") as layout_only:
            self.assertFalse(layout_only.in_vocab("привет"))
            self.assertFalse(layout_only.in_vocab("в"))
            with layout_only.with_whitelist(["квазибренд"]) as lwl:
                self.assertTrue(lwl.in_vocab("КвазиБренд"))

        # 2. Correction metadata (kind, confidence, in_vocab) on OOV typo vs contextual real-word edit
        res_oov = self.sp.check("овочные консервы")
        self.assertEqual(res_oov.corrected, "овощные консервы")
        self.assertEqual(len(res_oov.corrections), 1)
        self.assertEqual(res_oov.corrections[0].kind, "typo")
        self.assertFalse(res_oov.corrections[0].in_vocab)
        self.assertGreaterEqual(res_oov.corrections[0].confidence, 0.80)

        res_ctx = self.sp.check("лампа 60 ват")
        self.assertEqual(res_ctx.corrected, "лампа 60 ватт")
        self.assertEqual(len(res_ctx.corrections), 1)
        self.assertEqual(res_ctx.corrections[0].kind, "typo")
        self.assertTrue(res_ctx.corrections[0].in_vocab)

        # 3. P0/P1 Zero-Harm cases preserved in BOTH Safe and Balanced
        for prof in ("safe", "balanced"):
            for phrase in (
                "фитинговых соединений",
                "фитинговые муфты",
                "не задвоить платеж",
                "не задвой платёж",
                "не задвой платеж",
                "платёж задвоен",
                "акционный товар",
                "крупные ритейлеры",
                "обшить стену рейками",
                "поездка по визе",
                "несколько слоёв краски",
                "период грейса",
            ):
                self.assertEqual(self.sp.fix(phrase, profile=prof), phrase, f"profile={prof} broke {phrase!r}")

    def test_v044_html_layout_merge_and_lexicon(self) -> None:
        for prof in ("safe", "balanced"):
            for phrase in (
                '<span class="x">Билайн</span>',
                "<span",
                "<br>",
                "Женщины&nbsp;Павла Филонова.",
                "nbsp",
                "Tctl",
                "Ctrl",
                "Light Effect Key.",
                "Key.",
                "Next.",
                "Fit.",
                "типа Б или",
                "пункта Б или В",
                "размер от S до М",
                "РАЗМЕР ОТ S ДО М",
                "небыстро",
                "сделать ревью кода",
                "одевается в секонде",
                "учебник математики 3 класс моро в 2 частях",
                "даркстор и вентзазор",
                "«https://example.com/?a=1&amp;ghbdtn»",
                "example.com/?x=1&amp;ghbdtn",
                "слово&nbsp;—https://example.com/?a=1&amp;ghbdtn",
                "https://example.com/Москва—ghbdtn?a=1&b=2",
                "https://example.com/«Москва»/ghbdtn?a=1&b=2",
                "https://example.com/search?flags=a&unused;ghbdtn",
                "https://example.com/search?flags=a&notused;ghbdtn",
                '"ghbdtn"@example.com',
                '"ghbdtn"@example.com.',
                '"ghbdtn vbh"@example.com',
                '"ghbdtn vbh"@[192.0.2.1]',
                '"ghbdtn vbh"@[ 192.0.2.1 ]',
                '"ghbdtn vbh"@[\r\n 192.0.2.1 ]',
                "ghbdtn@[ 192.0.2.1 ]",
                "<input data-x\u00a0ghbdtn>",
                "<x-catalog-product-recommendation-card ghbdtn>",
                "<x-item.v2 ghbdtn>",
                "<x-😀 ghbdtn>",
                "<![CDATA[ghbdtn]]>",
                "<!-- ghbdtn",
            ):
                self.assertEqual(self.sp.fix(phrase, profile=prof), phrase, f"profile={prof} broke {phrase!r}")
            self.assertEqual(self.sp.fix("<span>могозин</span>", profile=prof), "<span>магазин</span>")
            self.assertEqual(self.sp.fix('<a id="ghbdtn">могозин</a>', profile=prof), '<a id="ghbdtn">магазин</a>')
            self.assertEqual(
                self.sp.fix('<div title=текст id="ghbdtn">могозин</div>', profile=prof),
                '<div title=текст id="ghbdtn">магазин</div>',
            )
            self.assertEqual(
                self.sp.fix('<div data-имя="x" id="ghbdtn">vbh</div>', profile=prof),
                '<div data-имя="x" id="ghbdtn">мир</div>',
            )
            self.assertEqual(
                self.sp.fix('<button @click="go" id="ghbdtn">vbh</button>', profile=prof),
                '<button @click="go" id="ghbdtn">мир</button>',
            )
            self.assertEqual(
                self.sp.fix('<div data-и\u0306мя="x" id="ghbdtn">vbh</div>', profile=prof),
                '<div data-и\u0306мя="x" id="ghbdtn">мир</div>',
            )
            self.assertEqual(
                self.sp.fix('<div data-a\u00a0b="x" id="ghbdtn">vbh</div>', profile=prof),
                '<div data-a\u00a0b="x" id="ghbdtn">мир</div>',
            )
            self.assertEqual(
                self.sp.fix("<svg><g data-ghbdtn>ghbdtn</g></svg>", profile=prof),
                "<svg><g data-ghbdtn>привет</g></svg>",
            )
            self.assertEqual(
                self.sp.fix('<поле id="ghbdtn">ghbdtn</поле>', profile=prof),
                '<поле id="ghbdtn">привет</поле>',
            )
            self.assertEqual(
                self.sp.fix('<℮ id="ghbdtn">ghbdtn</℮>', profile=prof),
                '<℮ id="ghbdtn">привет</℮>',
            )
            self.assertEqual(
                self.sp.fix("<SKU>ghbdtn</SKU>", profile=prof),
                "<SKU>привет</SKU>",
            )
            self.assertEqual(
                self.sp.fix("<ID>ghbdtn</ID>", profile=prof),
                "<ID>привет</ID>",
            )
            import xml.etree.ElementTree as ET

            xml_ent_in = '<!DOCTYPE SKU [<!ENTITY ghbdtn "hello">]><SKU>&ghbdtn;</SKU>'
            xml_ent_out = self.sp.fix(xml_ent_in, profile=prof)
            self.assertEqual(xml_ent_out, xml_ent_in)
            root = ET.fromstring(xml_ent_out)
            self.assertEqual(root.tag, "SKU")
            self.assertEqual(root.text, "hello")

            xml_dtd_in = '<!DOCTYPE ghbdtn [<!ENTITY vbh "hello"> <!ENTITY rb "]">]><ghbdtn>&vbh; &rb; ghbdtn</ghbdtn>'
            xml_dtd_out = self.sp.fix(xml_dtd_in, profile=prof)
            self.assertEqual(
                xml_dtd_out,
                '<!DOCTYPE ghbdtn [<!ENTITY vbh "hello"> <!ENTITY rb "]">]><ghbdtn>&vbh; &rb; привет</ghbdtn>',
            )
            root2 = ET.fromstring(xml_dtd_out)
            self.assertEqual(root2.tag, "ghbdtn")
            self.assertEqual(root2.text, "hello ] привет")

            xml_short_in = '<!DOCTYPE SKU [<!ENTITY x "hello">]><SKU>&x;</SKU>'
            self.assertEqual(self.sp.fix(xml_short_in, profile=prof), xml_short_in)
            self.assertEqual(ET.fromstring(self.sp.fix(xml_short_in, profile=prof)).text, "hello")

            xml_ogham_in = '<!DOCTYPE SKU [<!ENTITY ghbdtn\u1680vbh "hello">]><SKU>abc&ghbdtn\u1680vbh;</SKU>'
            self.assertEqual(self.sp.fix(xml_ogham_in, profile=prof), xml_ogham_in)
            xml_cyr_in = '<!DOCTYPE SKU [<!ENTITY _моя_сущность "hello">]><SKU>abc&_моя_сущность; vbh</SKU>'
            xml_cyr_out = self.sp.fix(xml_cyr_in, profile=prof)
            self.assertEqual(
                xml_cyr_out,
                '<!DOCTYPE SKU [<!ENTITY _моя_сущность "hello">]><SKU>abc&_моя_сущность; мир</SKU>',
            )
            self.assertEqual(ET.fromstring(xml_cyr_out).text, "abchello мир")

            md_url_in = "[ссылка](https://example.com/search?flags=a&unused;ghbdtn)"
            self.assertEqual(self.sp.fix(md_url_in, profile=prof), md_url_in)
            self.assertEqual(
                self.sp.fix("[могозин](https://example.com/search?flags=a&unused;ghbdtn)", profile=prof),
                "[магазин](https://example.com/search?flags=a&unused;ghbdtn)",
            )
            self.assertEqual(
                self.sp.fix("<https://example.com/search?flags=a&unused;ghbdtn>", profile=prof),
                "<https://example.com/search?flags=a&unused;ghbdtn>",
            )
            self.assertEqual(
                self.sp.fix("[могозин](<https://example.com/search?flags=a&unused;ghbdtn>)", profile=prof),
                "[магазин](<https://example.com/search?flags=a&unused;ghbdtn>)",
            )
            self.assertEqual(
                self.sp.fix("[x](https://a.ru/?x=a&nbsp;ghbdtn)", profile=prof),
                "[x](https://a.ru/?x=a&nbsp;ghbdtn)",
            )
            self.assertEqual(self.sp.fix("[x](../ghbdtn)", profile=prof), "[x](../ghbdtn)")
            self.assertEqual(
                self.sp.fix("[Файл](архив/отчет.pdf?автор=ghbdtn)", profile=prof),
                "[Файл](архив/отчет.pdf?автор=ghbdtn)",
            )
            self.assertEqual(self.sp.fix("[Файл](отчот.pdf)", profile=prof), "[Файл](отчот.pdf)")
            self.assertEqual(self.sp.fix("[Файл](отчот/)", profile=prof), "[Файл](отчот/)")
            self.assertEqual(self.sp.fix("[Файл](отчот#)", profile=prof), "[Файл](отчот#)")
            self.assertEqual(self.sp.fix("[Файл](отчот.pdf#)", profile=prof), "[Файл](отчот.pdf#)")
            self.assertEqual(self.sp.fix("[Файл](отчот.pdf?)", profile=prof), "[Файл](отчот.pdf?)")
            self.assertEqual(self.sp.fix("[слово](могозин?)", profile=prof), "[слово](магазин?)")
            self.assertEqual(
                self.sp.fix("[label](https://example.com/a)ghbdtn", profile=prof),
                "[label](https://example.com/a)привет",
            )
            self.assertEqual(
                self.sp.fix("[x](https://a.ru/a)[могозин](https://b.ru)", profile=prof),
                "[x](https://a.ru/a)[магазин](https://b.ru)",
            )
            self.assertEqual(
                self.sp.fix("[слово](могозин)", profile=prof),
                "[слово](магазин)",
            )
            self.assertEqual(
                self.sp.fix("ghbdtn=www.foo@example.com", profile=prof),
                "ghbdtn=www.foo@example.com",
            )
            self.assertEqual(
                self.sp.fix("текст=example.com/?a=1&unused;ghbdtn", profile=prof),
                "текст=example.com/?a=1&unused;ghbdtn",
            )
            pi_recover_in = "<!oops[ <?pi ghbdtn ?> <?broken ]>"
            self.assertEqual(self.sp.fix(pi_recover_in, profile=prof), pi_recover_in)
            self.assertEqual(
                self.sp.fix('<x-widget hidden id="ghbdtn">могозин</x-widget>', profile=prof),
                '<x-widget hidden id="ghbdtn">магазин</x-widget>',
            )
            self.assertEqual(
                self.sp.fix('<a title="open <b id=ghbdtn>vbh</b>', profile=prof),
                '<a title="open <b id=ghbdtn>мир</b>',
            )
            self.assertEqual(self.sp.fix("<!-- ok --> ghbdtn", profile=prof), "<!-- ok --> привет")
            self.assertEqual(self.sp.fix("ghbdtn&nbsp;user@example.com", profile=prof), "привет&nbsp;user@example.com")
            self.assertEqual(
                self.sp.fix("слово&nbsp;«https://example.com/?a=1&amp;x»&nbsp;ghbdtn", profile=prof),
                "слово&nbsp;«https://example.com/?a=1&amp;x»&nbsp;привет",
            )
            self.assertEqual(
                self.sp.fix("https://example.com/a&nLt;ghbdtn", profile=prof),
                "https://example.com/a&nLt;привет",
            )
            self.assertEqual(
                self.sp.fix("https://example.com/a&nGt;ghbdtn", profile=prof),
                "https://example.com/a&nGt;привет",
            )
            self.assertEqual(
                self.sp.fix("https://example.com/abc&#0000000160;ghbdtn", profile=prof),
                "https://example.com/abc&#0000000160;привет",
            )
            self.assertEqual(self.sp.fix("ghbdtn<br>vbh", profile=prof), "привет<br>мир")
            self.assertEqual(self.sp.fix("</span>ghbdtn", profile=prof), "</span>привет")
            self.assertEqual(self.sp.fix("<span>pyf.</span>", profile=prof), "<span>знаю</span>")
            self.assertEqual(self.sp.fix("ОБHF<JNRF", profile=prof), "ОБРАБОТКА")
            self.assertEqual(self.sp.fix("могозин&nbsp;павла", profile=prof), "магазин&nbsp;павла")
            self.assertEqual(self.sp.fix("k.,k.", profile=prof), "люблю")
            self.assertEqual(
                self.sp.fix("прописи для дошклников 5-6 лет отзывы", profile=prof),
                "прописи для дошкольников 5-6 лет отзывы",
            )
        with RuSpell("none") as no_model:
            self.assertEqual(no_model.fix("<fyr"), "Банк")
            self.assertEqual(no_model.fix("ghbdtn<br>vbh"), "привет<br>мир")
            self.assertEqual(no_model.fix('<a id="ghbdtn">vbh</a>'), '<a id="ghbdtn">мир</a>')
        for w in ("небыстро", "ревью", "код-ревью", "секонде", "моро", "даркстор", "вентзазор", "предзаполнен"):
            self.assertTrue(self.sp.in_vocab(w), f"expected in_vocab({w!r}) == True")

    def test_v045_feedback_error_model_and_lexicon(self) -> None:
        cases = [
            ("проволка стальная", "проволока стальная"),
            ("стальная проволка", "стальная проволока"),
            ("купить проволку", "купить проволоку"),
            ("скороводка антипригарная", "сковородка антипригарная"),
            ("сковордка антипригарная", "сковородка антипригарная"),
            ("катридж для принтера", "картридж для принтера"),
            ("катриджи для принтера", "картриджи для принтера"),
            ("пух утинный", "пух утиный"),
            ("утинный пух", "утиный пух"),
            ("бируша для сна", "беруши для сна"),
            ("беруша для сна", "беруши для сна"),
            ("киссон для скважины", "кессон для скважины"),
            ("купить на расспродаже", "купить на распродаже"),
            ("бешенно стучит", "бешено стучит"),
            ("он ответственнен", "он ответственен"),
            ("он могущественнен", "он могущественен"),
            ("в дифеците", "в дефиците"),
        ]
        for prof in ("safe", "balanced"):
            for src, want in cases:
                self.assertEqual(
                    self.sp.fix(src, profile=prof),
                    want,
                    f"profile={prof} fix({src!r}) != {want!r}",
                )
            for keep in (
                "Иудейская каббала",
                "Йоханнесбург",
                "Мы проехали через Арденны.",
                "штат Теннесси",
                "Арианна",
                "самоосознание",
                "троостит",
                "говорил завуалированно",
                "у десятинной церкви",
                "вкус тахинной халвы",
                "ноэль",
                "штоллен",
                "гаррет",
                "кауффман",
                "блютуз колонка",
                "блютус колонка",
                "челлендж",
                "челендж",
                "глутамин",
                "глютамин",
                "декстрон",
                "дикстрон",
            ):
                self.assertEqual(self.sp.fix(keep, profile=prof), keep, f"profile={prof} broke {keep!r}")
                self.assertFalse(self.sp.check(keep, profile=prof).changed, f"profile={prof} check.changed for {keep!r}")
        for keep_safe in ("карта голд", "улица чайкина", "штат Теннеси", "беретта", "ссорное дело", "палетт"):
            self.assertEqual(self.sp.fix(keep_safe, profile="safe"), keep_safe, f"safe broke {keep_safe!r}")
        for w in ("впн", "усб", "пвз", "гкл", "гвл", "чпу", "шим", "ттх", "превью", "ноэль", "беруши", "кессон"):
            self.assertTrue(self.sp.in_vocab(w), f"expected in_vocab({w!r}) == True")
        for bad in ("проволка", "скороводка", "катридж", "утинный", "бируша", "бируши", "киссон"):
            self.assertFalse(self.sp.in_vocab(bad), f"expected in_vocab({bad!r}) == False")

    def test_v050_lexicon_and_infrared_typo(self) -> None:
        for prof in ("safe", "balanced"):
            for src, want in (
                ("инфрокрасный теплый пол", "инфракрасный теплый пол"),
                ("инфрокрасная лампа", "инфракрасная лампа"),
                ("инфрокрасное излучение", "инфракрасное излучение"),
                ("инфрокрасные обогреватели", "инфракрасные обогреватели"),
            ):
                self.assertEqual(self.sp.fix(src, profile=prof), want, f"profile={prof} fix({src!r}) != {want!r}")
            for keep in (
                "купить термовентилятор и аэрогрильницу",
                "антипробуксовочная система и лыжероллеры",
                "бумагоуничтожитель для офиса",
                "поездка в муром",
                "кракелюр и гальваника",
            ):
                self.assertEqual(self.sp.fix(keep, profile=prof), keep, f"profile={prof} broke {keep!r}")
                self.assertFalse(self.sp.check(keep, profile=prof).changed, f"profile={prof} changed {keep!r}")
        for w in ("инфракрасный", "термовентилятор", "аэрогрильница", "бумагоуничтожитель", "лыжероллеры", "муром"):
            self.assertTrue(self.sp.in_vocab(w), f"expected in_vocab({w!r}) == True")
        self.assertFalse(self.sp.in_vocab("инфрокрасный"))

    def test_v051_layout_boundaries_and_feedback(self) -> None:
        for prof in ("safe", "balanced"):
            for keep in (
                '"Greige',
                'оттенок 08 "Greige topaz"',
                "<str",
                "nbsp;The",
                'result.jpg"',
                "o'stin",
                "b.well",
                "dr.joys",
                "logitech mx keys s",
                "keys mx logitech",
                "nerf",
                "Сектор вузов Англии",
                "берцы мужские",
                "крабики для волос",
                "bombbar топпинг",
                "бандо купальник",
                "велосипед стант",
                "втирка для ногтей",
                "кейс для мультиметра",
                "билед линзы h4",
                "кубик рубика 3x3",
                "Маск оказался богаче",
                "Мерцу предложили встречу",
                "кодить ботанически прайм",
                "Сколько стоят «решалы»",
                "опытный продакт и роль продакта",
                "альгинатная маска войс",
                "бэушный ноутбук и йогуртовый десерт",
            ):
                self.assertEqual(self.sp.fix(keep, profile=prof), keep, f"profile={prof} broke {keep!r}")
                self.assertFalse(self.sp.check(keep, profile=prof).changed, f"profile={prof} changed {keep!r}")
            for src, want in (
                ('"ghbdtn vbh"', '"привет мир"'),
                ('"vbh ghbdtn"', '"мир привет"'),
                ('"ghbdtn, vbh!"', '"привет, мир!"'),
                ('"nj и "слово"', 'Это и "слово"'),
                ('Скажи "ghbdtn vbh"', 'Скажи "привет мир"'),
                ("купить iphone ntktajy", "купить iphone телефон"),
                ("samsung xt[jk", "samsung чехол"),
                ("asus regbnm", "asus купить"),
            ):
                self.assertEqual(self.sp.fix(src, profile=prof), want, f"profile={prof} fix({src!r}) != {want!r}")
        with RuSpell("none") as no_model:
            for keep in ('"Greige', "<str", "nbsp;The", 'result.jpg"', "o'stin", "b.well", "dr.joys"):
                self.assertEqual(no_model.fix_layout(keep), keep)
            self.assertEqual(no_model.fix_layout('"ghbdtn vbh"'), '"привет мир"')
            self.assertEqual(no_model.fix_layout('"rhfy'), "Экран")
        for w in ("вузов", "загсов", "гостов", "берцы", "крабики", "топпинг", "мультиметра", "продакт", "бэушный"):
            self.assertTrue(self.sp.in_vocab(w), f"expected in_vocab({w!r}) == True")
        self.assertFalse(self.sp.in_vocab("нордекс"))
        with self.sp.with_whitelist(["нордекс"]) as wl_sp:
            self.assertEqual(
                wl_sp.fix("корм для питомцев сухой нордекс"),
                "корм для питомцев сухой нордекс",
            )

    def test_v052_layout_repeats_merge_hyphen_and_lexicon(self) -> None:
        for prof in ("safe", "balanced"):
            for keep in (
                "tp-cd 18/70-c li-i bl",
                ", xtr, deore xt",
                "shimano xtr, deore xt",
                "deore xt, xtr",
                "батарея на 42 Вт*ч или 60 Вт*ч",
                "не защищают от слёживания",
                "с полулитром холодного напитка",
                "Росатом и Ростех",
                "магний малат и глицинат",
                "мист для тела",
                "начос и поке",
                "пеленальный комод",
                "спф в стике",
                "попытки додавить решение",
                "многолетних подтоплений",
            ):
                self.assertEqual(self.sp.fix(keep, profile=prof), keep, f"profile={prof} broke {keep!r}")
                self.assertFalse(self.sp.check(keep, profile=prof).changed, f"profile={prof} changed {keep!r}")
            for src, want in (
                ("cvt fe regbnm", "cvt fe купить"),
                ("макасины для девочки", "мокасины для девочки"),
                ("rnj-nj bp-pf gj-heccrb", "кто-то из-за по-русски"),
                ("fg brc pthrfkj", "fg икс зеркало"),
                ('rjhpbyf lkz hdd 3,5"', 'корзина для hdd 3,5"'),
                ("vf[ dt,", "мах веб"),
                ("е щё", "ещё"),
            ):
                self.assertEqual(self.sp.fix(src, profile=prof), want, f"profile={prof} fix({src!r}) != {want!r}")
        r_clean = self.sp.check(
            "Eau de Parfum, Le Parfum, Parfum, Extrait de Parfum. Kuga, kuga. Обновление ПО по USB.",
            find_repeat_words=True,
        )
        self.assertEqual([c for c in r_clean.corrections if c.kind == "repeat"], [])
        r_emoji = self.sp.check("😀 Parfum Parfum,", find_repeat_words=True)
        self.assertEqual(len(r_emoji.corrections), 1)
        rc = r_emoji.corrections[0]
        self.assertEqual((rc.kind, rc.word, rc.pos, rc.len, rc.utf16_pos, rc.utf16_len), ("repeat", "Parfum", 9, 6, 10, 6))
        for bad in ("полу-литра", "полу-литру", "полу-литром", "полу-литре", "макасин", "макасины"):
            self.assertFalse(self.sp.in_vocab(bad), f"expected in_vocab({bad!r}) == False")
        for good in ("полулитром", "мокасины", "подтоплений", "мист", "начос", "поке", "пеленальный", "малат", "стике", "додавить", "росатом"):
            self.assertTrue(self.sp.in_vocab(good), f"expected in_vocab({good!r}) == True")
        with self.sp.with_whitelist(["альфабренд", "люксмарка", "могозин"]) as wl:
            self.assertEqual(
                wl.fix("товар альфабренд, серия люксмарка и могозин"),
                "товар альфабренд, серия люксмарка и могозин",
            )
            self.assertTrue(wl.in_vocab("альфабренд"))
            self.assertFalse(self.sp.in_vocab("альфабренд"))
        self.assertEqual(self.sp.fix("батарея на 42 Вт&times;ч или 60 Вт&#215;ч"), "батарея на 42 Вт&times;ч или 60 Вт&#215;ч")
        self.assertEqual(self.sp.fix("d café ghbdtn"), "d café привет")
        self.assertEqual(self.sp.fix("ghbdtn München d"), "привет München d")
        self.assertEqual([c for c in self.sp.check("все все\u0308", find_repeat_words=True).corrections if c.kind == "repeat"], [])
        r_comb = self.sp.check("все\u0308 все\u0308", find_repeat_words=True)
        self.assertEqual([(c.kind, c.word, c.pos, c.len, c.utf16_pos, c.utf16_len) for c in r_comb.corrections], [("repeat", "все\u0308", 5, 4, 5, 4)])
        self.assertEqual([c for c in self.sp.check("C C#", find_repeat_words=True).corrections if c.kind == "repeat"], [])
        self.assertEqual([c.word for c in self.sp.check("C# C#,", find_repeat_words=True).corrections if c.kind == "repeat"], ["C#"])

    def test_v053_feedback_and_rulemma_v080_lexicon(self) -> None:
        keep_cases = (
            "Профессор медуниверситета выступил на конференции",
            "За неделю в травмпункт областной больницы обратились 390 пациентов",
            "медвуз",
            "медвуза",
            "медвузы",
            "медколледжем",
            "ветклиника",
            "онкоцентр",
            "кардиоцентр",
            "медсправок",
            "медорганизаций",
            "Турлов не видит существенного риска делистинга",
            "Бернем предложил новый план благоустройства",
            "биотин пребиотики пробиотики метабиотик деним алоказия полосит направленно",
        )
        for prof in ("safe", "balanced"):
            for text in keep_cases:
                res = self.sp.check(text, profile=prof)
                self.assertFalse(res.changed, f"profile={prof} changed {text!r} -> {res.corrected!r}")
            self.assertEqual(self.sp.fix("купитьтелефон", profile=prof), "купить телефон")
            self.assertEqual(self.sp.fix("макасины для девочки", profile=prof), "мокасины для девочки")
        for good in ("медуниверситета", "травмпункт", "медвуз", "турлов", "бернем", "пробиотики", "направленно"):
            self.assertTrue(self.sp.in_vocab(good), f"expected in_vocab({good!r}) == True")

    def test_v054_feedback_and_rulemma_v081_lexicon(self) -> None:
        keep_cases = (
            "воздухан",
            "воздухана",
            "воздухане",
            "воздуханами",
            "воздуханах",
            "В обсуждении классической пьесы героя назвали воздуханом",
            "Программа здоровьесбережения школьников стартует осенью",
            "здоровьесберегающих",
            "Меры семьесбережения обсудили на региональном форуме",
            "семьесберегающие",
            "народосбережения",
            "народосберегающих",
            "теплосбережения",
            "теплосберегающей",
            "водосбережения",
            "водосберегающих",
            "природосбережения",
            "Филиппо: разговор Макрона и Бернема указывает на стремление к эскалации",
            "Тимати, Басков и Билан выступили на концерте",
            "мист",
            "мистов",
        )
        for prof in ("safe", "balanced"):
            for text in keep_cases:
                res = self.sp.check(text, profile=prof)
                self.assertFalse(res.changed, f"profile={prof} changed {text!r} -> {res.corrected!r}")
            self.assertEqual(self.sp.fix("купитьтелефон", profile=prof), "купить телефон")
            self.assertEqual(self.sp.fix("докумен", profile=prof), "документ")
            self.assertEqual(self.sp.fix("филиппа", profile=prof), "филиппа")
            self.assertEqual(self.sp.fix("тимоти", profile=prof), "тимоти")
        for good in (
            "воздухан",
            "воздухана",
            "воздухане",
            "здоровьесбережение",
            "здоровьесбережения",
            "семьесбережения",
            "народосбережения",
            "теплосберегающей",
            "водосберегающих",
            "природосбережения",
            "филиппо",
            "тимати",
            "мист",
        ):
            self.assertTrue(self.sp.in_vocab(good), f"expected in_vocab({good!r}) == True")

    def test_v055_feedback_and_rulemma_v082_lexicon(self) -> None:
        keep_cases = (
            "блэкаут",
            "блэкаута",
            "блэкауту",
            "блэкаутом",
            "блэкауте",
            "блэкауты",
            "блэкаутов",
            "блэкаутам",
            "блэкаутами",
            "блэкаутах",
            "Жители города предупредили о возможном блэкауте после аварии",
            "безвиз",
            "безвиза",
            "безвизу",
            "безвизом",
            "безвизе",
            "безвизы",
            "безвизов",
            "Россиянам продлили безвиз в популярную соседнюю страну",
            "поездка без виз",
            "въезд без визы",
            "умеров",
            "умерова",
            "умерову",
            "умеровым",
            "умерове",
            "Умеров: представители делегаций провели переговоры по видеосвязи",
            "гади",
            "Гади Айзенкот заявил о готовности сформировать правительство",
            "Лидер оппозиции Гади Айзенкот заявил о готовности сформировать правительство",
            "флизелин",
            "трансформер",
            "буддлея",
            "катальпа",
            "кордилина",
            "пилея",
            "приспособа",
            "калимбы",
            "хойя",
            "кран-букса",
            "возвращаем",
        )
        for prof in ("safe", "balanced"):
            for text in keep_cases:
                res = self.sp.check(text, profile=prof)
                self.assertFalse(res.changed, f"profile={prof} changed {text!r} -> {res.corrected!r}")
                self.assertEqual(res.corrected, text, f"profile={prof} corrected {text!r} -> {res.corrected!r}")
            self.assertEqual(self.sp.fix("купитьтелефон", profile=prof), "купить телефон")
            self.assertEqual(self.sp.fix("ради", profile=prof), "ради")
            self.assertEqual(self.sp.fix("зумеров", profile=prof), "зумеров")
        for trunc in ("председ", "специалис", "задержа", "возможнос", "прес", "систе", "органи", "спос"):
            self.assertFalse(self.sp.in_vocab(trunc), f"expected truncated token in_vocab({trunc!r}) == False")
        for good in (
            "блэкауте",
            "блэкауты",
            "блэкаутах",
            "безвиз",
            "безвиза",
            "безвизе",
            "умеров",
            "умерова",
            "гади",
            "флизелин",
            "трансформер",
            "буддлея",
            "катальпа",
            "кордилина",
            "пилея",
            "приспособа",
            "калимбы",
            "хойя",
            "возвращаем",
        ):
            self.assertTrue(self.sp.in_vocab(good), f"expected in_vocab({good!r}) == True")
        self.assertFalse(self.sp.in_vocab("хой"))

    def test_v056_feedback_and_systemic_fixes(self) -> None:
        keep_cases = (
            # Systemic trailing single-letter OOV merge guard (segment.go)
            "по п. 2 статьи",
            "ст. 15 по п. 3",
            "дом на м. Сокольники",
            "до н. э.",
            "в IV веке до н. э. здесь жили люди",
            "по д. 12 прошли работы",
            "но т.к. ткань не тянется",
            "Ну т.е. как его носить-то?",
            "на м",
            "по п",
            "на размер больше м и роста выше 160",
            "Размер м и л очень отличаются",
            "сказал, что б сама выбирала",
            "но ж надо было спросить",
            # Documented 2->1 Zero-Harm trade-off (valid left Russian word + single-letter OOV)
            "сто л",
            "стал ь",
            "идё т",
            "новы й",
            "план ы",
            # Systemic bound "инвест" compound guard (OOV, including bigram-bearing "инвестстандарту") + curated Layer-2 paradigms
            "инвестстандарт",
            "инвестстандарту",
            "инвестсоглашение",
            "инвестсоглашения",
            "подготовили инвестсоглашения по проекту",
            "инвестрешение",
            "инвестрешения",
            "компания пересмотрела все инвестрешения на год",
            "инвестпрограмма",
            "инвесткомпании",
            "инвестфонд",
            "инвестклимат",
            "инвестбанков",
            "инвестпортфель",
            # Layer-2 paradigms & public surnames
            "алабай",
            "алабая",
            "хозяин потерял алабая во дворе",
            "правозащита",
            "правозащиты",
            "правозащиту",
            "эксперты обсуждали правозащиту на конференции",
            "положенец",
            "положенца",
            "положенцем",
            "положенце",
            "положенцы",
            "в статье упомянули положенца",
            "беглов",
            "беглова",
            "Беглов выступил на рабочей встрече",
            "кличко",
            "Кличко дал короткое интервью",
            # rulemma v0.8.4 (2026.12.14) sync
            "флис",
            "флиса",
            "флису",
            "флисовая",
            "флисовой",
            "флисовую",
            "тёплая флисовая куртка из мягкого флиса",
        )
        for prof in ("safe", "balanced"):
            for text in keep_cases:
                res = self.sp.check(text, profile=prof)
                self.assertFalse(res.changed, f"profile={prof} changed {text!r} -> {res.corrected!r}")
                self.assertEqual(res.corrected, text, f"profile={prof} corrected {text!r} -> {res.corrected!r}")
            self.assertEqual(self.sp.fix("жизн ь прекрасна", profile=prof), "жизнь прекрасна")
            self.assertEqual(self.sp.fix("ч то произошло", profile=prof), "что произошло")
            self.assertEqual(self.sp.fix("до л г", profile=prof), "долг")
            self.assertEqual(self.sp.fix("отменили встречу из за дождя", profile=prof), "отменили встречу из-за дождя")
            self.assertEqual(self.sp.fix("слабая", profile=prof), "слабая")
            self.assertEqual(self.sp.fix("белов", profile=prof), "белов")
            self.assertEqual(self.sp.fix("кличке", profile=prof), "кличке")
        self.assertEqual(
            self.sp.fix_layout("Tdutybq Поддубный"),
            "Евгений Поддубный",
        )
        self.assertEqual(
            self.sp.fix("Tdutybq Поддубный выступил на встрече", profile="safe"),
            "Евгений Поддубный выступил на встрече",
        )
        for oov in (
            "инвестстандарт",
            "инвестстандарту",
            "инвестсоглашение",
            "инвестсоглашения",
            "объед",
            "време",
            "мужчи",
            "организаци",
            "материа",
        ):
            self.assertFalse(self.sp.in_vocab(oov), f"expected in_vocab({oov!r}) == False")
        for good in (
            "алабая",
            "правозащита",
            "правозащиту",
            "правозащиты",
            "положенец",
            "положенца",
            "инвестрешения",
            "инвестпрограмма",
            "инвесткомпании",
            "инвестфонд",
            "инвестклимат",
            "инвестбанк",
            "инвестпортфель",
            "беглов",
            "беглова",
            "кличко",
            "флис",
            "флисовый",
            "флисовой",
        ):
            self.assertTrue(self.sp.in_vocab(good), f"expected in_vocab({good!r}) == True")

    def test_v057_feedback_and_systemic_fixes(self) -> None:
        keep_cases = (
            # Systemic numeric SKU/model-code layout guard (ruspell.go)
            "ctk 496",
            "lfh 0327",
            "hjr 3 ff s h",
            "купить lfh 0327",
            "шланг радиатора lfh 0327 цена",
            "реле hjr 3 ff s h",
            "496 ctk",
            "ctk\u00a0496",
            "ctk 496 lfh 0327",
            # Systemic "сверх" compound prefixoid guard (segment.go)
            "В парламент внесен законопроект о налоге на сверхдоходы физических лиц",
            "на сверхдоходы физических лиц",
            "сверхвыручка",
            "сверхнагрузка",
            "сверхрентабельность",
            # Completed oblique tech paradigms & curated Layer-2 paradigms / comparatives / public names
            "мужчина ехал на электросамокате по набережной",
            "передвижение на электросамокатах ограничили",
            "управление электросамокатом в парке",
            "турнир по паделу прошел на паделе в зале",
            "тональный кушон в кушоне",
            "новый шоппер и покупка в шоппере",
            "хелат магния в хелате",
            "трегер на трегере",
            "в ведомстве рассказали о ночном сбитии беспилотников",
            "аналитики обсудили политические хотелки сторон",
            "пока за окном дубак, выращиваем зелень дома",
            "щенка американской акиты нашли волонтеры",
            "после условки гражданин вернулся домой",
            "на провокацию сразу прилетела ответка",
            "специалисты стали востребованнее на рынке труда",
            "рацион стал сбалансированнее, а эффект выраженнее",
            "решения стали осмысленнее, структурированнее и продуманнее",
            "Лепсу нагадали перемены в новом году",
            "Роднина оценила новую инициативу",
            "Навка рассказала о подготовке шоу",
            "Ямаль получил травму перед матчем",
            "Никола Зимний отмечается 19 декабря",
            "Визит Никола Пашиняна на выставку",
            "ролик про сикс севен стал популярным",
            # rulemma v0.8.5 (2026.12.15) hyphenated modern lexicon sync
            "замена кран-буксы в смесителе",
            "подобрать кран-буксу для крана",
        )
        for prof in ("safe", "balanced"):
            for text in keep_cases:
                res = self.sp.check(text, profile=prof)
                self.assertFalse(res.changed, f"profile={prof} changed {text!r} -> {res.corrected!r}")
                self.assertEqual(res.corrected, text, f"profile={prof} corrected {text!r} -> {res.corrected!r}")
            self.assertEqual(self.sp.fix("fr, 32700", profile=prof), "акб 32700")
            self.assertEqual(self.sp.fix("l;b 20", profile=prof), "джи 20")
            self.assertEqual(self.sp.fix("rfr 100", profile=prof), "как 100")
            self.assertEqual(self.sp.fix("сверхнормы", profile=prof), "сверх нормы")
            self.assertEqual(self.sp.fix("сверхплана", profile=prof), "сверх плана")
            self.assertEqual(
                self.sp.fix("gjltkrb bp lthtdf yf yjdsqujl vfkmxbre", profile=prof),
                "поделки из дерева на новый год мальчику",
            )
            self.assertEqual(
                self.sp.fix("ndjhxtcrbt buhirb kz ltntq 9-10 ktn yf cfqnt", profile=prof),
                "творческие buhirb kz детей 9-10 лет на сайте",
            )
            self.assertEqual(self.sp.fix("samsung d rfr nfr", profile=prof), "samsung d как так")
            self.assertEqual(self.sp.fix("Canon 5 D, rfr regbnm", profile=prof), "Canon 5 D, как купить")
            self.assertEqual(self.sp.fix("iphone 5 c rfr regbnm", profile=prof), "iphone 5 c как купить")
            self.assertEqual(self.sp.fix("samsung z b rfr nfr", profile=prof), "samsung z b как так")
            self.assertEqual(self.sp.fix("rfr regbnm c 5 iphone", profile=prof), "как купить c 5 iphone")
            self.assertEqual(self.sp.fix("Casio ctk b, rfr regbnm", profile=prof), "Casio ctk b, как купить")
            self.assertEqual(self.sp.fix("rfr regbnm b ctk Casio", profile=prof), "как купить b ctk Casio")
            self.assertEqual(self.sp.fix("casio ctk c rfr regbnm", profile=prof), "casio ctk c как купить")
            self.assertEqual(self.sp.fix("shimano xtr c, rfr regbnm", profile=prof), "shimano xtr c, как купить")
            self.assertEqual(self.sp.fix("logitech keys c rfr regbnm", profile=prof), "logitech keys c как купить")
            self.assertEqual(self.sp.fix("Casio fr, b rfr regbnm", profile=prof), "Casio fr, b как купить")
            self.assertEqual(self.sp.fix("Casio ctk xtr b rfr regbnm", profile=prof), "Casio ctk xtr и как купить")
            self.assertEqual(self.sp.fix("logitech keys 5 b rfr regbnm", profile=prof), "logitech keys 5 и как купить")
            self.assertEqual(self.sp.fix("496 ctk: regbnm", profile=prof), "496 ctk: купить")
            self.assertEqual(self.sp.fix("496 ctk; regbnm", profile=prof), "496 ctk; купить")
            self.assertEqual(self.sp.fix("496 cnf: regbnm", profile=prof), "496 cnf: купить")
            self.assertEqual(self.sp.fix("496 cnf; regbnm", profile=prof), "496 cnf; купить")
            self.assertEqual(self.sp.fix("496 hfl: regbnm", profile=prof), "496 hfl: купить")
            self.assertEqual(self.sp.fix("496 hfl; regbnm", profile=prof), "496 hfl; купить")
            self.assertEqual(self.sp.fix("496 ctk… regbnm", profile=prof), "496 ctk… купить")
            self.assertEqual(self.sp.fix("ctk 496… regbnm", profile=prof), "ctk 496… купить")
            self.assertEqual(self.sp.fix("yj; b", profile=prof), "нож и")
            self.assertEqual(self.sp.fix("k.,k. b", profile=prof), "люблю и")
            self.assertEqual(self.sp.fix("Casio yj; b regbnm", profile=prof), "Casio yj; и купить")
            self.assertEqual(self.sp.fix("Casio yj; ctk 496", profile=prof), "Casio yj; ctk 496")
            self.assertEqual(self.sp.fix("ue; regbnm", profile=prof), "ue; купить")
            self.assertEqual(self.sp.fix("regbnm ue;", profile=prof), "купить гуж")
            self.assertEqual(self.sp.fix("Yjdsqujl. Вручка приехала", profile=prof), "Новый год. Внучка приехала")
            self.assertEqual(self.sp.fix("regbnmntktajy. Довери пять лет", profile=prof), "купить телефон. Дочери пять лет")
            self.assertEqual(self.sp.fix("regbnmntktajy довери", profile=prof), "купить телефон доверия")
            self.assertEqual(self.sp.fix("regbnmntktajy довери", profile=prof, by_words=True), "купить телефон дочери")
            self.assertEqual(self.sp.fix("regbnmntktajy довери", profile=prof, disable_split=True), "купитьтелефон дочери")
            self.assertEqual(self.sp.fix("regbnmntktajy довери", profile=prof, disable_segmentation=True), "купитьтелефон дочери")
            self.assertEqual(self.sp.fix("rnjnj пришел", profile=prof), "кто-то пришел")
            self.assertEqual(self.sp.fix("они могнут прийти", profile=prof), "они могут прийти")
            self.assertEqual(self.sp.fix("новые подобности происшествия", profile=prof), "новые подробности происшествия")
        self.assertEqual(self.sp.fix_layout("ctk 496"), "ctk 496")
        self.assertEqual(self.sp.fix_layout("ctk\u00a0496"), "ctk\u00a0496")
        self.assertEqual(self.sp.fix_layout("lfh 0327"), "lfh 0327")
        self.assertEqual(self.sp.fix_layout("hjr 3 ff s h"), "hjr 3 ff s h")
        self.assertEqual(self.sp.fix_layout("496 ctk: regbnm"), "496 ctk: купить")
        self.assertEqual(self.sp.fix_layout("496 cnf; regbnm"), "496 cnf; купить")
        self.assertEqual(self.sp.fix_layout("496 hfl: regbnm"), "496 hfl: купить")
        self.assertEqual(self.sp.fix_layout("496 ctk… regbnm"), "496 ctk… купить")
        self.assertEqual(self.sp.fix_layout("Canon 5 D, rfr regbnm"), "Canon 5 D, как купить")
        self.assertEqual(self.sp.fix_layout("iphone 5 c rfr regbnm"), "iphone 5 c как купить")
        self.assertEqual(self.sp.fix_layout("samsung z b rfr nfr"), "samsung z b как так")
        self.assertEqual(self.sp.fix_layout("Casio ctk b, rfr regbnm"), "Casio ctk b, как купить")
        self.assertEqual(self.sp.fix_layout("rfr regbnm b ctk Casio"), "как купить b ctk Casio")
        self.assertEqual(self.sp.fix_layout("shimano xtr c, rfr regbnm"), "shimano xtr c, как купить")
        self.assertEqual(self.sp.fix_layout("logitech keys c rfr regbnm"), "logitech keys c как купить")
        self.assertEqual(self.sp.fix_layout("regbnmntktajy довери"), "купитьтелефон довери")
        self.assertEqual(self.sp.fix_layout("партнеров Rbtdf"), "партнеров Киева")
        # Structured check metadata parity: protected SKU + emoji coordinates
        res_sku = self.sp.check("496 cnf: regbnm")
        self.assertEqual(res_sku.corrected, "496 cnf: купить")
        self.assertEqual(len(res_sku.corrections), 1)
        self.assertEqual(res_sku.corrections[0].word, "regbnm")
        self.assertEqual(res_sku.corrections[0].corrected, "купить")
        self.assertEqual(res_sku.corrections[0].byte_start, 9)
        self.assertEqual(res_sku.corrections[0].byte_end, 15)
        res_emoji = self.sp.check("🚀 yjdsqujl.")
        self.assertEqual(res_emoji.corrected, "🚀 новый год.")
        self.assertEqual(len(res_emoji.corrections), 1)
        c0 = res_emoji.corrections[0]
        self.assertEqual((c0.kind, c0.word, c0.corrected), ("layout", "yjdsqujl", "новый год"))
        self.assertEqual((c0.pos, c0.len, c0.byte_start, c0.byte_end, c0.utf16_pos, c0.utf16_len), (2, 8, 5, 13, 3, 8))
        for oov in ("сверхвыручка", "сверхрентабельность", "могнут", "холодъ"):
            self.assertFalse(self.sp.in_vocab(oov), f"expected in_vocab({oov!r}) == False")
        with self.sp.with_whitelist(["холодъ"]) as wl:
            self.assertEqual(wl.fix("производитель мороженого холодъ"), "производитель мороженого холодъ")
        for good in (
            "электросамокате",
            "сверхдоходы",
            "сбитии",
            "востребованнее",
            "хотелки",
            "дубак",
            "акиты",
            "условки",
            "ответка",
            "лепсу",
            "роднина",
            "навка",
            "ямаль",
            "никола",
            "севен",
            "сикс",
            "кран-буксы",
        ):
            self.assertTrue(self.sp.in_vocab(good), f"expected in_vocab({good!r}) == True")


if __name__ == "__main__":
    unittest.main()
