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
            [cls.go_bin, "build", "-trimpath", "-buildvcs=false", "-tags", "wasm_thin", "-ldflags=-s -w", "-o", str(cls.thin_wasm), "./cmd/ruspell-wasm"],
            cwd=ROOT,
            env=env,
            check=True,
        )
        subprocess.run(
            [cls.go_bin, "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", str(cls.core_wasm), "./cmd/ruspell-wasm"],
            cwd=ROOT,
            env=env,
            check=True,
        )

    def test_wasm_artifacts_built(self) -> None:
        self.assertTrue(self.thin_wasm.is_file())
        self.assertTrue(self.core_wasm.is_file())
        # Thin profile MUST be smaller than core profile
        self.assertLess(self.thin_wasm.stat().st_size, self.core_wasm.stat().st_size)

    def test_wasm_binaries_hygiene_no_checkout_path(self) -> None:
        for artifact in (self.thin_wasm, self.core_wasm):
            raw = artifact.read_bytes()
            self.assertNotIn(str(ROOT).encode("utf-8"), raw, f"absolute repo path leaked into {artifact}")
            self.assertNotIn(b"/home/", raw, f"/home/ build path leaked into {artifact}")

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
  for (const keep of ['<span class="x">Билайн</span>', "Женщины&nbsp;Павла", "nbsp", "Tctl", "Light Effect Key.", '"Greige', "<str", "nbsp;The", 'result.jpg"', "o'stin", "b.well", "dr.joys"]) {
    const lk = JSON.parse(globalThis.ruspellCall("fix_layout", keep));
    if (!lk.ok || lk.data !== keep) throw new Error("thin guardrail failed for " + keep + ": " + JSON.stringify(lk));
  }
  const lQuote = JSON.parse(globalThis.ruspellCall("fix_layout", '"ghbdtn vbh"'));
  if (!lQuote.ok || lQuote.data !== '"привет мир"') throw new Error("thin paired quote layout failed: " + JSON.stringify(lQuote));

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
    if (typeof c.in_vocab !== "boolean") {
      throw new Error(`missing boolean in_vocab on WASM correction: ${JSON.stringify(c)}`);
    }
  }
  const ivOk = JSON.parse(globalThis.ruspellCall("in_vocab", "фитинговых"));
  const ivOov = JSON.parse(globalThis.ruspellCall("in_vocab", "овочные"));
  if (!ivOk.ok || ivOk.data !== true || !ivOov.ok || ivOov.data !== false) {
    throw new Error(`WASM in_vocab mismatch: ok=${JSON.stringify(ivOk)} oov=${JSON.stringify(ivOov)}`);
  }

  // v0.4.5 feedback fixes & lexicon sync in WASM core
  for (const [src, want] of [
    ["проволка стальная", "проволока стальная"],
    ["скороводка антипригарная", "сковородка антипригарная"],
    ["пух утинный", "пух утиный"],
    ["бешенно стучит", "бешено стучит"],
    ["купить на расспродаже", "купить на распродаже"],
    ["бируша для сна", "беруши для сна"],
    ["киссон для скважины", "кессон для скважины"],
    ["Иудейская каббала", "Иудейская каббала"],
    ["Йоханнесбург", "Йоханнесбург"],
    ["самоосознание", "самоосознание"],
    ["троостит", "троостит"],
    ["инфрокрасный теплый пол", "инфракрасный теплый пол"],
    ["ноэль", "ноэль"],
    ["logitech mx keys s", "logitech mx keys s"],
    ["nerf", "nerf"],
    ["o'stin", "o'stin"],
    ["Сектор вузов Англии", "Сектор вузов Англии"],
    ["берцы мужские", "берцы мужские"],
    ["кейс для мультиметра", "кейс для мультиметра"],
    ["опытный продакт", "опытный продакт"],
    ['Скажи "ghbdtn vbh"', 'Скажи "привет мир"'],
    ["tp-cd 18/70-c li-i bl", "tp-cd 18/70-c li-i bl"],
    [", xtr, deore xt", ", xtr, deore xt"],
    ["cvt fe regbnm", "cvt fe купить"],
    ["батарея на 42 Вт*ч или 60 Вт*ч", "батарея на 42 Вт*ч или 60 Вт*ч"],
    ["не защищают от слёживания", "не защищают от слёживания"],
    ["с полулитром холодного напитка", "с полулитром холодного напитка"],
    ["макасины для девочки", "мокасины для девочки"],
    ["мист для тела и начос", "мист для тела и начос"],
    ["пеленальный комод", "пеленальный комод"],
    ["Росатом и подтоплений", "Росатом и подтоплений"],
  ]) {
    const r = JSON.parse(globalThis.ruspellCall("fix", src));
    if (!r.ok || r.data !== want) {
      throw new Error(`WASM v0.4.5+ fix(${src}) = ${JSON.stringify(r)}, want ${want}`);
    }
  }
  const repClean = JSON.parse(globalThis.ruspellCall("check", "Eau de Parfum, Le Parfum, Parfum. Обновление ПО по USB.", { find_repeat_words: true }));
  if (!repClean.ok || (repClean.data.corrections || []).length !== 0) {
    throw new Error(`WASM v0.5.2 repeat clean failed: ${JSON.stringify(repClean)}`);
  }
  const emojiRepeatIn = "😀 Parfum Parfum,";
  const repHit = JSON.parse(globalThis.ruspellCall("check", emojiRepeatIn, { find_repeat_words: true }));
  if (!repHit.ok || repHit.data.corrections.length !== 1) {
    throw new Error(`WASM v0.5.2 repeat hit count failed: ${JSON.stringify(repHit)}`);
  }
  const rc = repHit.data.corrections[0];
  if (
    rc.kind !== "repeat" ||
    rc.word !== "Parfum" ||
    rc.pos !== 9 ||
    rc.len !== 6 ||
    rc.utf16_pos !== 10 ||
    rc.utf16_len !== 6 ||
    emojiRepeatIn.slice(rc.utf16_pos, rc.utf16_pos + rc.utf16_len) !== "Parfum"
  ) {
    throw new Error(`WASM v0.5.2 repeat coords/kind failed: ${JSON.stringify(rc)}`);
  }
  for (const w of ["впн", "ноэль", "беруши", "термовентилятор", "инфракрасный", "вузов", "берцы", "мультиметра", "продакт", "полулитром", "мокасины", "подтоплений", "мист", "стике", "росатом"]) {
    const iv = JSON.parse(globalThis.ruspellCall("in_vocab", w));
    if (!iv.ok || iv.data !== true) {
      throw new Error(`WASM v0.4.5+ in_vocab(${w}) failed: ${JSON.stringify(iv)}`);
    }
  }
  for (const bad of ["полу-литром", "макасины"]) {
    const iv = JSON.parse(globalThis.ruspellCall("in_vocab", bad));
    if (!iv.ok || iv.data !== false) {
      throw new Error(`WASM v0.5.2 in_vocab(${bad}) expected false: ${JSON.stringify(iv)}`);
    }
  }

  // P1 #1 regression: JSON-like text strings MUST be processed verbatim, never treated as options JSON!
  for (const literal of ["{}", '{"id":1}', '{"text":"купитьтелефон"}']) {
    const rf = JSON.parse(globalThis.ruspellCall("fix", literal));
    const wantLit = literal === '{"text":"купитьтелефон"}' ? '{"text":"купить телефон"}' : literal;
    if (!rf.ok || rf.data !== wantLit) {
      throw new Error(`JSON-like fix literal failed for ${literal}: got ${JSON.stringify(rf)}`);
    }
    const rc = JSON.parse(globalThis.ruspellCall("check", literal));
    if (!rc.ok || rc.data.original !== literal || rc.data.corrected !== wantLit) {
      throw new Error(`JSON-like check literal failed for ${literal}: got ${JSON.stringify(rc)}`);
    }
  }

  // Typed options via 3rd object argument OR explicit JS request object
  const opt3 = JSON.parse(globalThis.ruspellCall("fix", "лампа 60 ват", { by_words: true }));
  if (!opt3.ok || opt3.data !== "лампа 60 ват") {
    throw new Error("3rd-arg options object failed: " + JSON.stringify(opt3));
  }
  const optObj = JSON.parse(globalThis.ruspellCall("fix", { text: "лампа 60 ват", by_words: true }));
  if (!optObj.ok || optObj.data !== "лампа 60 ват") {
    throw new Error("request object failed: " + JSON.stringify(optObj));
  }

  // P1 #4 & Pass 2 P1 #2 regression: invalid argument types (both nested and top-level ArrayBuffer/TypedArray/Array)
  // and oversize payloads MUST return JSON errors without crashing OR resetting active engine state!
  const ovSet = JSON.parse(globalThis.ruspellCall("with_overrides", '{"слово":"один"}'));
  if (!ovSet.ok) throw new Error("with_overrides failed: " + JSON.stringify(ovSet));
  const statsBefore = JSON.parse(globalThis.ruspellCall("stats"));
  const fpBefore = statsBefore.data.fingerprint;
  if (JSON.parse(globalThis.ruspellCall("fix", "слово")).data !== "один") {
    throw new Error("override did not take effect before negative tests");
  }

  const badBuf = new ArrayBuffer(16);
  const badLoad = JSON.parse(globalThis.ruspellLoadTable("bigrams.tsv.gz", badBuf));
  if (badLoad.ok) throw new Error("expected error for ArrayBuffer in ruspellLoadTable");
  const badInitNested = JSON.parse(globalThis.ruspellInit({ "unigrams.tsv.gz": badBuf }));
  if (badInitNested.ok) throw new Error("expected error for nested ArrayBuffer in ruspellInit");
  for (const badTop of [badBuf, new Uint8Array(16), []]) {
    const rBadTop = JSON.parse(globalThis.ruspellInit(badTop));
    if (rBadTop.ok) throw new Error("expected error for non-plain top-level arg in ruspellInit");
  }
  const oversize = JSON.parse(globalThis.ruspellInit({ "unigrams.tsv.gz": new Uint8Array(33 * 1024 * 1024) }));
  if (oversize.ok) throw new Error("expected error for >32 MiB payload in ruspellInit");

  // Confirm Go WASM runtime survived all invalid calls AND kept engine fingerprint & overrides intact!
  const statsAfter = JSON.parse(globalThis.ruspellCall("stats"));
  if (statsAfter.data.fingerprint !== fpBefore) {
    throw new Error(`ruspellInit bad args clobbered engine fingerprint: ${statsAfter.data.fingerprint} != ${fpBefore}`);
  }
  if (JSON.parse(globalThis.ruspellCall("fix", "слово")).data !== "один") {
    throw new Error("ruspellInit bad args reset active overrides");
  }
  const afterErr = JSON.parse(globalThis.ruspellCall("fix", "купитьтелефон"));
  if (!afterErr.ok || afterErr.data !== "купить телефон") {
    throw new Error("WASM runtime did not survive bad argument calls: " + JSON.stringify(afterErr));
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
