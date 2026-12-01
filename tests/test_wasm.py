"""End-to-end WebAssembly verification for thin and core profiles (Node.js runner)."""
from __future__ import annotations

import json
import os
import shutil
import subprocess
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
BIN_DIR = ROOT / "bin"


def _find_go() -> str | None:
    env_go = os.environ.get("GO")
    if env_go and Path(env_go).is_file():
        return env_go
    found = shutil.which("go")
    if found:
        return found
    local_go = Path.home() / ".local" / "bin" / "go"
    return str(local_go) if local_go.is_file() else None


class TestWasmProfiles(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.go_bin = _find_go()
        cls.node_bin = shutil.which("node")
        if not cls.go_bin:
            raise unittest.SkipTest("Go compiler not found")
        goroot = subprocess.check_output([cls.go_bin, "env", "GOROOT"], text=True).strip()
        cand_paths = [
            Path(goroot) / "misc" / "wasm" / "wasm_exec.js",
            Path(goroot) / "lib" / "wasm" / "wasm_exec.js",
        ]
        cls.wasm_exec = next((p for p in cand_paths if p.is_file()), None)
        if cls.wasm_exec is None:
            raise unittest.SkipTest(f"wasm_exec.js not found under GOROOT={goroot}")

        BIN_DIR.mkdir(parents=True, exist_ok=True)
        cls.thin_wasm = BIN_DIR / "ruspell-thin.wasm"
        cls.core_wasm = BIN_DIR / "ruspell-core.wasm"
        env = {**os.environ, "GOOS": "js", "GOARCH": "wasm"}
        subprocess.run(
            [cls.go_bin, "build", "-tags", "wasm_thin", "-ldflags=-s -w", "-o", str(cls.thin_wasm), "./cmd/ruspell-wasm"],
            cwd=ROOT,
            env=env,
            check=True,
        )
        subprocess.run(
            [cls.go_bin, "build", "-ldflags=-s -w", "-o", str(cls.core_wasm), "./cmd/ruspell-wasm"],
            cwd=ROOT,
            env=env,
            check=True,
        )

    def test_wasm_artifacts_built(self) -> None:
        self.assertTrue(self.thin_wasm.is_file())
        self.assertTrue(self.core_wasm.is_file())
        # Thin profile MUST be smaller than core profile
        self.assertLess(self.thin_wasm.stat().st_size, self.core_wasm.stat().st_size)

    def test_thin_and_core_wasm_in_nodejs(self) -> None:
        if not self.node_bin:
            self.skipTest("node not installed")

        js_script = r"""
const fs = require("fs");
const path = require("path");
const { performance } = require("perf_hooks");
const wasmExecPath = process.argv[1];
const thinPath = process.argv[2];
const corePath = process.argv[3];
const modelDir = process.argv[4];

require(wasmExecPath);

async function boot(wasmFile) {
  const t0 = performance.now();
  const go = new Go();
  const bytes = fs.readFileSync(wasmFile);
  const { instance } = await WebAssembly.instantiate(bytes, go.importObject);
  go.run(instance); // runs until select{}
  const bootMs = performance.now() - t0;
  return { bootMs };
}

(async () => {
  // 1. Thin profile
  const thinInfo = await boot(thinPath);
  if (globalThis.ruspellProfile() !== "thin") throw new Error("expected thin profile");
  const l1 = JSON.parse(globalThis.ruspellFixLayout("ghbdtn vbh"));
  if (!l1.ok || l1.data !== "привет мир") throw new Error("thin fix_layout failed: " + JSON.stringify(l1));
  const l2 = JSON.parse(globalThis.ruspellCall("fix_layout", "купить xiaomi bosch iphone"));
  if (!l2.ok || l2.data !== "купить xiaomi bosch iphone") throw new Error("thin guardrail failed");

  // 2. Core profile with full on-demand model load
  const coreInfo = await boot(corePath);
  if (globalThis.ruspellProfile() !== "core") throw new Error("expected core profile");
  const preLayout = JSON.parse(globalThis.ruspellCall("fix_layout", "gj;fkeqcnf"));
  if (!preLayout.ok || preLayout.data !== "пожалуйста") throw new Error("core pre-model layout failed");

  const tLoad = performance.now();
  const files = {};
  for (const name of ["manifest.json", "unigrams.tsv.gz", "valid_words.fc.gz", "bigrams.tsv.gz"]) {
    files[name] = new Uint8Array(fs.readFileSync(path.join(modelDir, name)));
  }
  const initRes = JSON.parse(globalThis.ruspellInit(files));
  const loadMs = performance.now() - tLoad;
  if (!initRes.ok || initRes.data.bigrams !== 500000) {
    throw new Error("core init failed: " + JSON.stringify(initRes));
  }

  const text = "🚀 Старт\nкупитьтелефон и в ме сте\nлампа 60 ват";
  const chk = JSON.parse(globalThis.ruspellCall("check", text));
  if (!chk.ok || chk.data.corrected !== "🚀 Старт\nкупить телефон и вместе\nлампа 60 ватт") {
    throw new Error("core check mismatch: " + JSON.stringify(chk));
  }
  // Verify JavaScript native UTF-16 slicing matches utf16_pos / utf16_len on emoji + newline + Cyrillic!
  for (const c of chk.data.corrections) {
    const sliced = text.slice(c.utf16_pos, c.utf16_pos + c.utf16_len);
    if (sliced !== c.word) {
      throw new Error(`JS UTF-16 slice mismatch: slice(${c.utf16_pos},${c.utf16_pos + c.utf16_len})=${JSON.stringify(sliced)} != ${JSON.stringify(c.word)}`);
    }
  }
  console.log(JSON.stringify({
    ok: true,
    version: globalThis.ruspellVersion(),
    thin_boot_ms: Math.round(thinInfo.bootMs * 10) / 10,
    core_boot_ms: Math.round(coreInfo.bootMs * 10) / 10,
    core_model_load_ms: Math.round(loadMs * 10) / 10,
  }));
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
"""
        proc = subprocess.run(
            [
                self.node_bin,
                "-e",
                js_script,
                str(self.wasm_exec),
                str(self.thin_wasm),
                str(self.core_wasm),
                str(ROOT / "model"),
            ],
            capture_output=True,
            text=True,
            timeout=60,
        )
        self.assertEqual(proc.returncode, 0, f"WASM Node test failed:\nstdout={proc.stdout}\nstderr={proc.stderr}")
        parsed = json.loads(proc.stdout.strip().splitlines()[-1])
        self.assertTrue(parsed["ok"])


if __name__ == "__main__":
    unittest.main()
