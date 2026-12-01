"""Integration tests verifying public examples (Go/Python/CLI) and Jupyter notebooks."""
from __future__ import annotations

import json
import os
import re
import shutil
import subprocess
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
EXAMPLES_DIR = ROOT / "examples"

MANIFEST_MODEL_VERSION = json.loads((ROOT / "model" / "manifest.json").read_text(encoding="utf-8"))["model_version"]

EXPECTED_GO_OUTPUTS = {
    "01_layout_fixer": [
        "-> привет мир",
        "-> Привет, мир!",
        "-> пожалуйста, хорошо",
        "-> я пошел в магазин",
        "-> купить iphone",
        "-> купить xiaomi bosch iphone",
    ],
    "02_zero_harm_guardrails": [
        "-> купить макита и RTX-4070",
        "-> кабель 256гб 12в https://rulemma.ru/tools/",
        "-> XVII век ГОСТ Iа IIб",
        "-> купить болгарка",
        "repeat check: 1 issue(s)",
    ],
    "03_typo_correction_basics": [
        "Corrected: Привет, хочу купить телефон и синхрофазотрон!",
        '"kind": "typo"',
        '"синхрофазотрон"',
    ],
    "04_load_model": [
        f"Model {MANIFEST_MODEL_VERSION}:",
        "-> привет, хочу купить телефон и кроссовки!",
        "-> Нужен аккумулятор и монитор для RTX-4070",
        "-> купить макита и болгарка по цене 15000 руб",
        "-> вайбовые видосы про промпты и нейросети",
    ],
    "05_cli_and_segmentation": [
        "500000 bigrams",
        "-> купить телефон и в общем не знаю",
        "-> кто-то позвонил из-за дождя",
        "-> вместе потому что кого-нибудь нет",
        "-> лампа 60 ватт и купить вату",
        "-> драгоценный металл и камень, но он метал копье",
        "-> много фотографий и 10 фотографий",
        "Contrast Safe    : Кто заменит Деппа в МГИМО, никада не поздно",
        "Contrast Balanced: Кто заменит Депо в МИМО, никогда не поздно",
        '"kind":"split"',
        '"kind":"merge"',
    ],
}

EXPECTED_PY_OUTPUTS = {
    "06_python_quickstart": [
        "ABI=1",
        "bigrams=500000",
        "-> привет, купить телефон и в общем не знаю!",
        "-> лампа 60 ватт и купить вату",
        "-> купить xiaomi bosch iphone и RTX-4070",
        "-> Пустая сума для хлеба висела на крюке.",
        "utf16_pos=9",
    ],
    "07_python_batch_and_whitelist": [
        "ghbdtn vbh -> привет мир",
        "купитьтелефон и ушм макита -> купить телефон и болгарка макита",
        "ктото ушел изза дождя -> кто-то ушел из-за дождя",
        "в ме сте с кем нибудь -> вместе с кем-нибудь",
        "лампа 60 ват и много фотографи -> лампа 60 ватт и много фотографий",
        "TSV processed: rows=3, changed=3",
    ],
}


class TestPublicExamples(unittest.TestCase):
    def test_go_examples_run(self) -> None:
        go_bin = shutil.which("go") or str(Path.home() / ".local" / "bin" / "go")
        if not Path(go_bin).exists():
            self.skipTest("go binary not available")
        go_dirs = sorted({p.parent for p in EXAMPLES_DIR.glob("[0-9][0-9]_*/main.go")})
        self.assertGreaterEqual(len(go_dirs), 3, "expected at least 3 Go examples in examples/")
        for d in go_dirs:
            with self.subTest(example=d.name):
                proc = subprocess.run(
                    [go_bin, "run", f"./examples/{d.name}"],
                    cwd=str(ROOT),
                    capture_output=True,
                    text=True,
                    check=False,
                )
                self.assertEqual(
                    proc.returncode,
                    0,
                    f"go run ./examples/{d.name} failed:\nSTDOUT:\n{proc.stdout}\nSTDERR:\n{proc.stderr}",
                )
                self.assertTrue(proc.stdout.strip(), f"{d.name} produced empty output")
                for needle in EXPECTED_GO_OUTPUTS.get(d.name, []):
                    self.assertIn(
                        needle,
                        proc.stdout,
                        f"{d.name} stdout missing expected snippet {needle!r}:\n{proc.stdout}",
                    )

    def test_cli_streaming_example(self) -> None:
        go_bin = shutil.which("go") or str(Path.home() / ".local" / "bin" / "go")
        if not Path(go_bin).exists():
            self.skipTest("go binary not available")
        # Verify CLI version, layout, check --json, and ordered multi-worker tsv
        p_ver = subprocess.run([go_bin, "run", "./cmd/ruspell", "version"], cwd=str(ROOT), capture_output=True, text=True)
        self.assertEqual(p_ver.returncode, 0, p_ver.stderr)
        self.assertIn("ruspell ", p_ver.stdout)

        p_lay = subprocess.run(
            [go_bin, "run", "./cmd/ruspell", "layout"],
            cwd=str(ROOT),
            input="ghbdtn vbh\nруддщ цщкдв\n",
            capture_output=True,
            text=True,
        )
        self.assertEqual(p_lay.returncode, 0, p_lay.stderr)
        self.assertEqual(p_lay.stdout, "привет мир\nhello world\n")

        tsv_in = "1\tкупитьтелефон\n2\tлампа 60 ват\n3\tв ме сте\n"
        p_tsv = subprocess.run(
            [go_bin, "run", "./cmd/ruspell", "tsv", "--model", "model", "--col", "1", "--workers", "2"],
            cwd=str(ROOT),
            input=tsv_in,
            capture_output=True,
            text=True,
        )
        self.assertEqual(p_tsv.returncode, 0, p_tsv.stderr)
        self.assertEqual(p_tsv.stdout, "1\tкупить телефон\n2\tлампа 60 ватт\n3\tвместе\n")

    def test_python_examples_run_when_present(self) -> None:
        py_scripts = sorted(EXAMPLES_DIR.glob("[0-9][0-9]_*/main.py"))
        if not py_scripts:
            self.skipTest("no Python examples yet (planned for v0.3.0)")
        env = dict(os.environ)
        env["PYTHONPATH"] = str(ROOT / "python")
        for script in py_scripts:
            with self.subTest(example=script.parent.name):
                proc = subprocess.run(
                    [sys.executable, str(script)],
                    cwd=str(ROOT),
                    env=env,
                    capture_output=True,
                    text=True,
                    check=False,
                )
                self.assertEqual(
                    proc.returncode,
                    0,
                    f"{script} failed (rc={proc.returncode}):\nSTDOUT:\n{proc.stdout}\nSTDERR:\n{proc.stderr}",
                )
                for needle in EXPECTED_PY_OUTPUTS.get(script.parent.name, []):
                    self.assertIn(
                        needle,
                        proc.stdout,
                        f"{script.parent.name} stdout missing expected snippet {needle!r}:\n{proc.stdout}",
                    )

    def test_jupyter_notebooks_valid_when_present(self) -> None:
        nb_dir = EXAMPLES_DIR / "notebooks"
        notebooks = sorted(nb_dir.glob("[0-9][0-9]_*.ipynb")) if nb_dir.exists() else []
        if not notebooks:
            self.skipTest("no Jupyter notebooks yet (planned for v0.3.0)")

        secret_re = re.compile(r"rlm_live_[A-Za-z0-9_-]{12,}")
        for nb_path in notebooks:
            with self.subTest(notebook=nb_path.name):
                data = json.loads(nb_path.read_text(encoding="utf-8"))
                self.assertEqual(data.get("nbformat"), 4)
                cells = data.get("cells", [])
                self.assertGreaterEqual(len(cells), 6)

                first = cells[0]
                self.assertEqual(first.get("cell_type"), "markdown")
                first_src = "".join(first.get("source", []))
                self.assertIn("colab.research.google.com/github/DimaKorshikov/ruspeller/", first_src)

                code_cells = 0
                exec_globals: dict = {}
                for idx, cell in enumerate(cells):
                    src = "".join(cell.get("source", []))
                    self.assertIsNone(secret_re.search(src), f"Hardcoded API key in {nb_path.name} cell {idx}")
                    if cell.get("cell_type") == "code":
                        code_cells += 1
                        self.assertEqual(cell.get("outputs"), [], f"Non-empty outputs in {nb_path.name} cell {idx}")
                        code_obj = compile(src, f"{nb_path.name}#cell{idx}", "exec")
                        # Execute every local cell in CI and capture output to verify live correctness
                        import contextlib, io

                        buf = io.StringIO()
                        old_cwd = os.getcwd()
                        try:
                            os.chdir(ROOT)
                            with contextlib.redirect_stdout(buf):
                                exec(code_obj, exec_globals)
                        finally:
                            os.chdir(old_cwd)
                        out_txt = buf.getvalue().strip()
                        self.assertTrue(out_txt, f"{nb_path.name} cell {idx} produced empty output")
                self.assertGreaterEqual(code_cells, 4)


if __name__ == "__main__":
    unittest.main()
