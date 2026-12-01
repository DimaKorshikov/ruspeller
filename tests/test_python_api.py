"""Comprehensive tests for the zero-dependency Python ctypes bindings (`python/ruspell`)."""
from __future__ import annotations

import gzip
import multiprocessing
import os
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
        self.assertEqual(self.sp.model_version, "2026.11.3")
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


if __name__ == "__main__":
    unittest.main()
