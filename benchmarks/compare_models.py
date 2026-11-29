"""Independent, isolated-subprocess benchmark for ruspell vs direct Russian spellcheck rivals.

Evaluates all participants using ONE shared word-level spelling scorer on pinned open datasets:
- RUSpellRU test (2,008 pairs, AI Forever SAGE, MIT)
- MultidomainGold test (4,107 pairs, 7 domains, AI Forever SAGE, MIT)
- RuSpellGold test (1,711 pairs, Apache-2.0 — explicitly reported as a 5-domain subset of MultidomainGold,
  NEVER averaged together as independent!)
- Statistical Clean-Text & Layout Zero-Harm suite (>= 1,500 independent clean inputs + EN->RU & RU->EN)

Each participant runs in its own fresh subprocess for honest cold-start latency, steady-state RSS,
and peak RSS measurement. Writes:
- benchmarks/results.json
- benchmarks/RESULTS.md
"""
from __future__ import annotations

import argparse
import difflib
import gzip
import json
import math
import multiprocessing
import os
import platform
import re
import resource
import subprocess
import sys
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DATA_DIR = ROOT / "benchmarks/data"
MODEL_DIR = ROOT / "model"
RESULTS_JSON = ROOT / "benchmarks/results.json"
RESULTS_MD = ROOT / "benchmarks/RESULTS.md"

TOKEN_RE = re.compile(r"[а-яёa-z0-9]+(?:-[а-яёa-z0-9]+)*", re.IGNORECASE)
CYR_WORD_RE = re.compile(r"[а-яёА-ЯЁ]{2,}")


def load_jsonl(path: Path) -> list[dict]:
    rows = []
    for line in path.read_text(encoding="utf-8-sig").splitlines():
        s = line.strip()
        if s:
            rows.append(json.loads(s))
    return rows


def norm_word(w: str) -> str:
    return w.lower().replace("ё", "е")


def extract_words(text: str) -> list[str]:
    return [norm_word(m.group(0)) for m in TOKEN_RE.finditer(text)]


def clopper_pearson_upper_95(k: int, n: int) -> float:
    """One-sided exact 95% upper confidence bound (percent) for k errors in n trials.
    For k=0: 1 - 0.05^(1/n). Uses Wilson/Beta approximation for k>0 without scipy.
    """
    if n <= 0:
        return 100.0
    if k == 0:
        return (1.0 - (0.05 ** (1.0 / n))) * 100.0
    # Accurate one-sided 95% normal/Wilson upper bound (z=1.6448536) + continuity correction
    p = k / n
    z = 1.6448536
    denom = 1.0 + (z * z) / n
    center = p + (z * z) / (2.0 * n)
    half = z * math.sqrt((p * (1.0 - p) + (z * z) / (4.0 * n)) / n)
    return min(100.0, ((center + half) / denom) * 100.0)


def score_predictions(sources: list[str], golds: list[str], preds: list[str]) -> dict:
    """Unified word-level spelling scorer handling 1->1, 1->N, and N->1 spans.

    Separately tracks:
    - tp: gold error span repaired to exact gold sequence
    - wrong_fix_on_typo: gold error span modified by model, but != gold
    - fn: gold error span left untouched by model
    - broken_clean: originally clean source word altered by model (Broken Rate denominator = clean_words)
    """
    total_words = 0
    clean_words = 0
    gold_edits = 0
    tp = 0
    wrong_fix_on_typo = 0
    fn = 0
    broken_clean = 0

    for src, gold, pred in zip(sources, golds, preds):
        s_toks = extract_words(src)
        g_toks = extract_words(gold)
        p_toks = extract_words(pred)
        total_words += len(s_toks)

        # Map each source span in gold alignment and pred alignment
        g_ops = difflib.SequenceMatcher(None, s_toks, g_toks, autojunk=False).get_opcodes()
        p_ops = difflib.SequenceMatcher(None, s_toks, p_toks, autojunk=False).get_opcodes()

        # Build per-source-index replacement map for predictions
        pred_map: dict[tuple[int, int], tuple[str, ...]] = {}
        pred_touched_idx: set[int] = set()
        for tag, i1, i2, j1, j2 in p_ops:
            if tag == "equal":
                continue
            pred_map[(i1, i2)] = tuple(p_toks[j1:j2])
            for idx in range(i1, i2):
                pred_touched_idx.add(idx)

        gold_error_idx: set[int] = set()
        for tag, i1, i2, j1, j2 in g_ops:
            if tag == "equal":
                continue
            gold_edits += 1
            for idx in range(i1, i2):
                gold_error_idx.add(idx)
            gold_repl = tuple(g_toks[j1:j2])
            if (i1, i2) in pred_map:
                if pred_map[(i1, i2)] == gold_repl:
                    tp += 1
                else:
                    wrong_fix_on_typo += 1
            else:
                # Check if model partially altered any token inside this gold error span
                if any(idx in pred_touched_idx for idx in range(i1, i2)):
                    wrong_fix_on_typo += 1
                else:
                    fn += 1

        # Clean words: source indices NOT in gold_error_idx
        for idx in range(len(s_toks)):
            if idx not in gold_error_idx:
                clean_words += 1
                if idx in pred_touched_idx:
                    broken_clean += 1
        # Pure insertions made by pred outside gold errors also count as broken_clean
        for (i1, i2), repl in pred_map.items():
            if i1 == i2 and (i1, i2) not in {(a, b) for t, a, b, _, _ in g_ops if t != "equal"}:
                broken_clean += len(repl)

    attempted = tp + wrong_fix_on_typo + broken_clean
    prec = (100.0 * tp / attempted) if attempted > 0 else 100.0
    rec = (100.0 * tp / gold_edits) if gold_edits > 0 else 0.0
    f1 = (2.0 * prec * rec / (prec + rec)) if (prec + rec) > 0 else 0.0
    broken_rate = (100.0 * broken_clean / clean_words) if clean_words > 0 else 0.0

    return {
        "total_words": total_words,
        "clean_words": clean_words,
        "gold_edits": gold_edits,
        "tp": tp,
        "wrong_fix_on_typo": wrong_fix_on_typo,
        "fn": fn,
        "broken_clean": broken_clean,
        "precision": round(prec, 2),
        "recall": round(rec, 2),
        "f1": round(f1, 2),
        "broken_rate_pct": round(broken_rate, 3),
    }


def read_proc_mb(field: str) -> float:
    try:
        for line in Path("/proc/self/status").read_text(encoding="utf-8").splitlines():
            if line.startswith(field + ":"):
                return float(line.split()[1]) / 1024.0
    except Exception:
        pass
    if field == "VmHWM":
        return resource.getrusage(resource.RUSAGE_SELF).ru_maxrss / 1024.0
    return 0.0


def apply_word_fixer(texts: list[str], fix_word_fn) -> list[str]:
    out = []
    for text in texts:
        def _rep(m: re.Match) -> str:
            w = m.group(0)
            low = w.lower()
            fixed = fix_word_fn(low)
            if not fixed or fixed == low:
                return w
            if w.isupper() and len(w) >= 2:
                return fixed.upper()
            if w[0].isupper():
                return fixed[0].upper() + fixed[1:]
            return fixed
        out.append(CYR_WORD_RE.sub(_rep, text))
    return out


_POOL_ENGINE = None


def _init_pool_worker(kind: str, data_dir: str) -> None:
    global _POOL_ENGINE
    if kind == "hunspell_ru":
        from spylls.hunspell import Dictionary
        _POOL_ENGINE = Dictionary.from_files(str(Path(data_dir) / "ru_RU"))
    elif kind == "pyspellchecker":
        from spellchecker import SpellChecker
        _POOL_ENGINE = SpellChecker(language="ru")
    elif kind == "autocorrect":
        from autocorrect import Speller
        _POOL_ENGINE = Speller("ru")


def _pool_fix_chunk(args: tuple[str, list[str]]) -> list[tuple[str, str]]:
    kind, words = args
    eng = _POOL_ENGINE
    out: list[tuple[str, str]] = []
    if kind == "hunspell_ru":
        for w in words:
            if eng.lookup(w):
                out.append((w, w))
            else:
                out.append((w, next(iter(eng.suggest(w)), w)))
    elif kind == "pyspellchecker":
        for w in words:
            if w in eng:
                out.append((w, w))
            else:
                out.append((w, eng.correction(w) or w))
    elif kind == "autocorrect":
        for w in words:
            out.append((w, eng.autocorrect_word(w)))
    return out


def parallel_word_table(kind: str, texts: list[str]) -> dict[str, str]:
    """Compute exact deterministic word->fix mapping for pure-Python word-level rivals
    using multiple workers AFTER single-thread speed/RSS have already been measured."""
    uniq = sorted({m.group(0).lower() for t in texts for m in CYR_WORD_RE.finditer(t) if len(m.group(0)) >= 3})
    n_workers = min(12, max(1, os.cpu_count() or 1))
    chunk_size = max(32, (len(uniq) + n_workers * 4 - 1) // (n_workers * 4))
    chunks = [(kind, uniq[i : i + chunk_size]) for i in range(0, len(uniq), chunk_size)]
    table: dict[str, str] = {}
    ctx = multiprocessing.get_context("fork")
    with ctx.Pool(processes=n_workers, initializer=_init_pool_worker, initargs=(kind, str(DATA_DIR))) as pool:
        for pairs in pool.imap_unordered(_pool_fix_chunk, chunks):
            for k, v in pairs:
                table[k] = v
    return table


def run_python_worker(key: str, inputs_path: Path, out_path: Path) -> int:
    texts: list[str] = json.loads(inputs_path.read_text(encoding="utf-8"))
    word_cnt = sum(len(t.split()) for t in texts)
    t0 = time.perf_counter()

    if key == "noop":
        load_ms = (time.perf_counter() - t0) * 1000.0
        load_rss = read_proc_mb("VmRSS")
        t1 = time.perf_counter()
        preds = list(texts)
        elapsed_ms = (time.perf_counter() - t1) * 1000.0
        peak_rss = read_proc_mb("VmHWM")
        wps = (word_cnt / (elapsed_ms / 1000.0)) if elapsed_ms > 0 else 0.0
        meta = {"model": "No-Op (оставить ввод)", "status": "ok", "disk_mb": 0.0}

    elif key in ("symspell_same_dict", "symspell_ru50k"):
        from symspellpy import SymSpell, Verbosity

        ss = SymSpell(max_dictionary_edit_distance=2, prefix_length=7)
        if key == "symspell_same_dict":
            dict_path = MODEL_DIR / "unigrams.tsv.gz"
            with gzip.open(dict_path, "rt", encoding="utf-8") as f:
                for line in f:
                    s = line.strip()
                    if not s or s.startswith("#"):
                        continue
                    w, freq_s = s.split("\t", 1)
                    ss.create_dictionary_entry(w, int(freq_s))
            disk_mb = dict_path.stat().st_size / (1024 * 1024)
            label = "symspellpy 6.10 (на униграммах ruspell)"
        else:
            dict_path = DATA_DIR / "symspell_ru_50k.txt"
            ss.load_dictionary(str(dict_path), term_index=0, count_index=1, encoding="utf-8")
            disk_mb = dict_path.stat().st_size / (1024 * 1024)
            label = "symspellpy 6.10 (ru_50k)"

        load_ms = (time.perf_counter() - t0) * 1000.0
        load_rss = read_proc_mb("VmRSS")

        def fix_w(w: str) -> str:
            if len(w) < 3:
                return w
            nw = w.replace("ё", "е")
            if nw in ss.words:
                return w
            sugs = ss.lookup(nw, Verbosity.TOP, max_edit_distance=2)
            return sugs[0].term if sugs else w

        t1 = time.perf_counter()
        preds = apply_word_fixer(texts, fix_w)
        elapsed_ms = (time.perf_counter() - t1) * 1000.0
        peak_rss = read_proc_mb("VmHWM")
        wps = (word_cnt / (elapsed_ms / 1000.0)) if elapsed_ms > 0 else 0.0
        meta = {"model": label, "status": "ok", "disk_mb": round(disk_mb, 2)}

    elif key == "hunspell_ru":
        from spylls.hunspell import Dictionary

        aff = DATA_DIR / "ru_RU.aff"
        dic = DATA_DIR / "ru_RU.dic"
        d = Dictionary.from_files(str(DATA_DIR / "ru_RU"))
        disk_mb = (aff.stat().st_size + dic.stat().st_size) / (1024 * 1024)
        load_ms = (time.perf_counter() - t0) * 1000.0
        load_rss = read_proc_mb("VmRSS")

        # 1) Honest single-thread throughput & RSS measurement on first 250 sentences
        sample = texts[:250]
        sample_words = sum(len(t.split()) for t in sample)
        t1 = time.perf_counter()
        cache: dict[str, str] = {}
        def fix_sample(w: str) -> str:
            if len(w) < 3:
                return w
            if w in cache:
                return cache[w]
            res = w if d.lookup(w) else next(iter(d.suggest(w)), w)
            cache[w] = res
            return res
        _ = apply_word_fixer(sample, fix_sample)
        elapsed_ms = (time.perf_counter() - t1) * 1000.0
        peak_rss = read_proc_mb("VmHWM")
        wps = (sample_words / (elapsed_ms / 1000.0)) if elapsed_ms > 0 else 0.0

        # 2) Exact deterministic full-corpus predictions (parallelized over unique words)
        table = parallel_word_table("hunspell_ru", texts)
        preds = apply_word_fixer(texts, lambda w: table.get(w, w))
        meta = {
            "model": "Hunspell (spylls + LibreOffice ru_RU, top-1)",
            "status": "ok",
            "disk_mb": round(disk_mb, 2),
        }

    elif key == "pyspellchecker":
        from spellchecker import SpellChecker

        sc = SpellChecker(language="ru")
        load_ms = (time.perf_counter() - t0) * 1000.0
        load_rss = read_proc_mb("VmRSS")

        sample = texts[:250]
        sample_words = sum(len(t.split()) for t in sample)
        t1 = time.perf_counter()
        cache: dict[str, str] = {}
        def fix_sample_ps(w: str) -> str:
            if len(w) < 3 or w in sc:
                return w
            if w in cache:
                return cache[w]
            fixed = sc.correction(w) or w
            cache[w] = fixed
            return fixed
        _ = apply_word_fixer(sample, fix_sample_ps)
        elapsed_ms = (time.perf_counter() - t1) * 1000.0
        peak_rss = read_proc_mb("VmHWM")
        wps = (sample_words / (elapsed_ms / 1000.0)) if elapsed_ms > 0 else 0.0

        table = parallel_word_table("pyspellchecker", texts)
        preds = apply_word_fixer(texts, lambda w: table.get(w, w))
        meta = {"model": "pyspellchecker 0.9.1 (ru)", "status": "ok", "disk_mb": 0.0}

    elif key == "autocorrect":
        from autocorrect import Speller

        sp = Speller("ru")
        load_ms = (time.perf_counter() - t0) * 1000.0
        load_rss = read_proc_mb("VmRSS")

        sample = texts[:250]
        sample_words = sum(len(t.split()) for t in sample)
        t1 = time.perf_counter()
        _ = [sp(t) for t in sample]
        elapsed_ms = (time.perf_counter() - t1) * 1000.0
        peak_rss = read_proc_mb("VmHWM")
        wps = (sample_words / (elapsed_ms / 1000.0)) if elapsed_ms > 0 else 0.0

        table = parallel_word_table("autocorrect", texts)
        preds = apply_word_fixer(texts, lambda w: table.get(w, w))
        meta = {"model": "autocorrect 2.6.1 (ru)", "status": "ok", "disk_mb": 0.0}

    else:
        raise ValueError(f"Unknown worker key: {key}")

    result = {
        **meta,
        "load_ms": round(load_ms, 2),
        "load_rss_mb": round(load_rss, 2),
        "peak_rss_mb": round(peak_rss, 2),
        "elapsed_ms": round(elapsed_ms, 2),
        "words": word_cnt,
        "words_per_sec": round(wps, 1),
        "predictions": preds,
    }
    out_path.write_text(json.dumps(result, ensure_ascii=False), encoding="utf-8")
    return 0


def run_ruspell_subprocess(eval_bin: Path, profile: str, mode: str, texts: list[str]) -> dict:
    with tempfile.TemporaryDirectory() as td:
        in_p = Path(td) / "in.json"
        out_p = Path(td) / "out.json"
        in_p.write_text(json.dumps(texts, ensure_ascii=False), encoding="utf-8")
        env = dict(os.environ)
        env["GOMAXPROCS"] = "1"  # honest single-thread baseline
        proc = subprocess.run(
            [
                str(eval_bin),
                "--model", str(MODEL_DIR),
                "--profile", profile,
                "--mode", mode,
                "--input", str(in_p),
                "--output", str(out_p),
            ],
            cwd=str(ROOT),
            env=env,
            capture_output=True,
            text=True,
            check=True,
        )
        _ = proc
        return json.loads(out_p.read_text(encoding="utf-8"))


def run_py_subprocess(key: str, texts: list[str], timeout_s: int = 180) -> dict:
    with tempfile.TemporaryDirectory() as td:
        in_p = Path(td) / "in.json"
        out_p = Path(td) / "out.json"
        in_p.write_text(json.dumps(texts, ensure_ascii=False), encoding="utf-8")
        try:
            proc = subprocess.run(
                [sys.executable, str(Path(__file__).resolve()), "--worker", key, "--input", str(in_p), "--output", str(out_p)],
                cwd=str(ROOT),
                capture_output=True,
                text=True,
                timeout=timeout_s,
                check=False,
            )
        except subprocess.TimeoutExpired:
            return {"status": "timeout", "error": f"timed out after {timeout_s}s"}
        if proc.returncode != 0:
            return {"status": "failed", "error": (proc.stderr or proc.stdout).strip()[-400:]}
        return json.loads(out_p.read_text(encoding="utf-8"))


def build_layout_and_clean_suite(multidomain_rows: list[dict]) -> dict:
    """Build >= 1,500 independent clean texts + separate EN->RU and RU->EN layout tests."""
    # 1) >= 2,000 independent clean Russian sentences (gold targets from MultidomainGold)
    clean_sentences: list[str] = []
    seen: set[str] = set()
    for r in multidomain_rows:
        g = r["correction"].strip()
        if g and g not in seen and len(g.split()) >= 3:
            seen.add(g)
            clean_sentences.append(g)
        if len(clean_sentences) >= 2000:
            break

    # 2) Clean mixed / brand / technical queries (testing layout Zero-Harm on out-of-whitelist & tech tokens)
    clean_mixed = [
        "купить xiaomi bosch iphone",
        "купить apple macbook pro",
        "купить makita dewalt bosch",
        "купить samsung galaxy s24",
        "видеокарта RTX-4070 и WD-40",
        "кабель 256гб 12в https://rulemma.ru/tools/",
        "XVII век ГОСТ Iа IIб",
        "На рисунке ось z и точка x",
        "Витамин c и пункт b",
        "python docker github nginx redis",
        "golang rust typescript react astro",
        "Email: example@example.com Url: http://mascow.com",
        "вайбовые видосы про промпты и нейросети",
        "селлер на маркетплейсе с кэшбэком",
        "бренд Grundfos и Kärcher и Knipex",
        "бренд Bridgestone и Michelin и Continental",
        "бренд Seiko и Tissot и Casio",
        "бренд Clarins и Shiseido и Clinique",
        "бренд Tefal и Rowenta и Krups",
        "бренд Barilla и Lavazza и Jacobs",
    ]
    all_clean_layout = clean_sentences + clean_mixed

    # 3) EN->RU and RU->EN regression cases from tests/golden/golden_layout.tsv
    en_ru_pairs: list[tuple[str, str]] = []
    ru_en_pairs: list[tuple[str, str]] = []
    for line in (ROOT / "tests/golden/golden_layout.tsv").read_text(encoding="utf-8").splitlines():
        s = line.strip()
        if not s or s.startswith("# ") or s == "#":
            continue
        parts = s.split("\t")
        if len(parts) < 3:
            continue
        inp, exp, cat = parts[0], parts[1], parts[2]
        if cat.startswith("layout_en_ru"):
            en_ru_pairs.append((inp, exp))
        elif cat.startswith("layout_ru_en"):
            ru_en_pairs.append((inp, exp))

    return {
        "clean_texts": all_clean_layout,
        "en_ru_pairs": en_ru_pairs,
        "ru_en_pairs": ru_en_pairs,
    }


def fmt_int(n: int | float) -> str:
    return f"{int(round(n)):,}".replace(",", " ")


def render_results_md(report: dict) -> str:
    env = report["environment"]
    ov = report["dataset_overlap"]
    layout = report["layout_benchmark"]
    lines = [
        f"# Результаты бенчмарка `ruspell {env['ruspell_version']}`",
        "",
        f"> **Дата замера:** {report['date']} · **Среда:** `{env['cpu']}`, `{env['os']}`, Go `{env['go_version']}`, Python `{env['python_version']}` (`GOMAXPROCS=1` для однопоточного Go)",
        f"> **Модель `ruspell`:** `model_version={env['model_version']}`, `unigrams={fmt_int(env['unigrams'])}`, `valid_words={fmt_int(env['valid_words'])}`, `disk={env['disk_mb']:.2f} МБ`, `HeapAlloc={env['heap_alloc_mb']:.1f} МБ` (`{fmt_int(env['heap_objects'])}` объектов), `RSS после загрузки={env['load_rss_mb']:.1f} МБ`, `пик RSS={env['peak_rss_mb']:.1f} МБ`, `старт={env['load_ms']:.0f} мс`",
        "",
        "## 1. Сводная таблица — Контур 1 (единый пословный оценщик, изолированные подпроцессы)",
        "",
        f"Методика: пословная оценка `Precision / Recall / F1` (регистр и `ё→е` свёрнуты, пунктуация не штрафуется), с отдельным учётом **`Broken Rate`** (доля испорченных изначально правильных слов) и `wrong_fix` (неверная замена на опечатке). Проверено пересечение наборов: **`{ov['ruspellgold_in_multidomain']}/{ov['ruspellgold_total']}` (`{ov['overlap_pct']:.1f}%`)** пар `RuSpellGold` входят в `MultidomainGold`, поэтому `RuSpellGold` показан отдельно как исторический 5-доменный срез и **не усредняется** с `MultidomainGold`.",
        "",
        "| Движок | `RUSpellRU` P / R / **F1** | `RUSpellRU` Broken | `MultidomainGold` P / R / **F1** | `Multidomain` Broken | `RuSpellGold` *(подмножество)* F1 | Старт | Пик RSS | Скорость (`слов/с`) |",
        "|---|---|---:|---|---:|---:|---:|---:|---:|",
    ]

    for m in report["models"]:
        if m.get("status") != "ok":
            lines.append(
                f"| {m['model']} | *{m['status']}* | — | *{m.get('note', '')}* | — | — | — | — | — |"
            )
            continue
        r1 = m["ruspellru"]
        r2 = m["multidomain"]
        r3 = m["ruspellgold_subset"]
        r1_s = f"{r1['precision']:.1f} / {r1['recall']:.1f} / **{r1['f1']:.1f}**"
        r2_s = f"{r2['precision']:.1f} / {r2['recall']:.1f} / **{r2['f1']:.1f}**" if r2 else "—"
        r2_b = f"{r2['broken_rate_pct']:.2f}%" if r2 else "—"
        r3_f1 = f"**{r3['f1']:.1f}**" if r3 else "—"
        sp_s = "—" if m.get("key") == "noop" else fmt_int(m["words_per_sec"])
        lines.append(
            f"| {m['model']} | {r1_s} | {r1['broken_rate_pct']:.2f}% | {r2_s} | {r2_b} | {r3_f1} | "
            f"{m['load_ms']:.0f} мс | {m['peak_rss_mb']:.1f} МБ | {sp_s} |"
        )

    lines += [
        "",
        "## 2. Сырые числители и знаменатели (`RUSpellRU test` 2 008 пар / `MultidomainGold test` 4 107 пар)",
        "",
        "| Движок | Набор | Всего слов | Чистых слов | Ошибок gold | TP (верно) | Wrong fix (на ошибке) | FN (пропуск) | Broken (порча чистых) |",
        "|---|---|---:|---:|---:|---:|---:|---:|---:|",
    ]
    for m in report["models"]:
        if m.get("status") != "ok":
            continue
        for ds_name, ds in [("RUSpellRU", m["ruspellru"]), ("MultidomainGold", m.get("multidomain"))]:
            if not ds:
                continue
            lines.append(
                f"| {m['model']} | {ds_name} | {fmt_int(ds['total_words'])} | {fmt_int(ds['clean_words'])} | {fmt_int(ds['gold_edits'])} | "
                f"{fmt_int(ds['tp'])} | {fmt_int(ds['wrong_fix_on_typo'])} | {fmt_int(ds['fn'])} | {fmt_int(ds['broken_clean'])} |"
            )

    lines += [
        "",
        "## 3. Независимый контроль раскладки (`EN→RU` и `RU→EN`) и статистический Zero-Harm",
        "",
        f"- **`EN→RU` (золотой набор):** `{layout['en_ru_ok']}/{layout['en_ru_total']}` (`{layout['en_ru_pct']:.1f}%`).",
        f"- **`RU→EN` (консервативный золотой набор):** `{layout['ru_en_ok']}/{layout['ru_en_total']}` (`{layout['ru_en_pct']:.1f}%`).",
        f"- **Статистический Zero-Harm (`FixLayout` на `{fmt_int(layout['clean_sentences'])}` независимых чистых строках = `{fmt_int(layout['clean_words'])}` слов):** испорчено **`{layout['clean_broken_sentences']}` строк (`{layout['clean_broken_pct']:.3f}%`)**, односторонняя 95%-я верхняя граница Clopper-Pearson = **`{layout['clean_upper_95_pct']:.3f}%`**.",
        f"- **Скорость `FixLayout` на реальных текстах (1 поток Go):** **`{fmt_int(layout['words_per_sec'])} слов/с`**.",
        "",
        "## 4. Внешние опубликованные ориентиры (разные протоколы оценки — не смешивать напрямую)",
        "",
        "| Ориентир | Протокол оценки | `RUSpellRU` P / R / F1 | `MultidomainGold` P / R / F1 | Примечание |",
        "|---|---|---|---|---|",
        "| **Yandex.Speller** *(облачный API)* | `ruspelleval` (без пунктуации) | 83.0 / 59.8 / **69.5** | 52.9 / 51.4 / **52.2** | Облако, лимиты 10k req / 10M chars, СБ ОРФО™ |",
        "| **JamSpell** *(опубликовано в SAGE)* | `ruspelleval` | 42.1 / 32.8 / **36.9** | 25.7 / 30.6 / **28.0** | Локально сборка на Python 3.12 упала на `SWIG AssertionError` |",
        "| **SAGE `fredt5-distilled-95m (ft.)`** | EACL 2024 `ERRANT Spell` | 83.5 / 74.8 / **78.9** | 77.2 / 69.9 / **73.4** | PyTorch-трансформер (сотни МБ, GPU) |",
        "| **GPT-4** *(опубликовано в SAGE EACL 2024)* | EACL 2024 `ERRANT Spell` | 54.9 / 76.7 / **64.0** | 25.4 / 68.0 / **37.0** | Низкий Precision на многодоменных текстах |",
        "",
    ]
    return "\n".join(lines)


def main() -> int:
    parser = argparse.ArgumentParser(description="Run independent ruspell vs rivals benchmark")
    parser.add_argument("--worker", help="Internal subprocess worker mode")
    parser.add_argument("--input", type=Path)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--reuse-rivals", action="store_true", help="Reuse unchanged external Python rival metrics from existing results.json")
    args = parser.parse_args()

    if args.worker:
        return run_python_worker(args.worker, args.input, args.output)

    # 1. Build native Go eval binary
    bin_dir = ROOT / "bin"
    bin_dir.mkdir(exist_ok=True)
    eval_bin = bin_dir / "eval_ruspell"
    go_bin = os.environ.get("GO") or "go"
    subprocess.run([go_bin, "build", "-o", str(eval_bin), "./benchmarks/eval_ruspell"], cwd=str(ROOT), check=True)
    go_ver = subprocess.check_output([go_bin, "version"], text=True).strip()

    # Read current version from version.go
    v_go = (ROOT / "version.go").read_text(encoding="utf-8")
    m_ver = re.search(r'Version\s*=\s*"([^"]+)"', v_go)
    ruspell_ver = m_ver.group(1) if m_ver else "unknown"

    # 2. Load datasets & verify RuSpellGold subset overlap
    ruspellru = load_jsonl(DATA_DIR / "ruspellru_test.json")
    multidomain = load_jsonl(DATA_DIR / "multidomain_test.json")
    ruspellgold = load_jsonl(DATA_DIR / "ruspellgold_test.json")

    md_pairs = {(r["source"], r["correction"]) for r in multidomain}
    rg_in_md = sum(1 for r in ruspellgold if (r["source"], r["correction"]) in md_pairs)
    overlap_info = {
        "ruspellgold_total": len(ruspellgold),
        "multidomain_total": len(multidomain),
        "ruspellgold_in_multidomain": rg_in_md,
        "overlap_pct": round(100.0 * rg_in_md / len(ruspellgold), 2),
    }
    print(f"[bench] Overlap check: RuSpellGold in MultidomainGold = {rg_in_md}/{len(ruspellgold)} ({overlap_info['overlap_pct']}%)")

    # Combine RUSpellRU + MultidomainGold in one pass per isolated subprocess so load_ms/RSS are measured once.
    # RuSpellGold (1,711) is a 100% subset of MultidomainGold -> score it from the exact same MultidomainGold
    # predictions without re-running duplicate sentences!
    n1 = len(ruspellru)
    n2 = len(multidomain)
    ru_src = [r["source"] for r in ruspellru]
    ru_gold = [r["correction"] for r in ruspellru]
    md_src = [r["source"] for r in multidomain]
    md_gold = [r["correction"] for r in multidomain]
    rg_src = [r["source"] for r in ruspellgold]
    rg_gold = [r["correction"] for r in ruspellgold]
    all_sources = ru_src + md_src

    md_index_by_pair: dict[tuple[str, str], int] = {}
    for idx, r in enumerate(multidomain):
        md_index_by_pair.setdefault((r["source"], r["correction"]), idx)
    rg_to_md_idx = [md_index_by_pair[(r["source"], r["correction"])] for r in ruspellgold]

    models_out: list[dict] = []

    # 3. Run ruspell (Safe & Balanced)
    ruspell_env_info: dict = {}
    for prof, key, label in [
        ("safe", "ruspell_safe", f"ruspell {ruspell_ver} (Safe, Go)"),
        ("balanced", "ruspell_balanced", f"ruspell {ruspell_ver} (Balanced, Go)"),
    ]:
        print(f"[bench] Running {label}...")
        res = run_ruspell_subprocess(eval_bin, prof, "fix", all_sources)
        preds = res["predictions"]
        md_preds = preds[n1 : n1 + n2]
        rg_preds = [md_preds[idx] for idx in rg_to_md_idx]
        s1 = score_predictions(ru_src, ru_gold, preds[:n1])
        s2 = score_predictions(md_src, md_gold, md_preds)
        s3 = score_predictions(rg_src, rg_gold, rg_preds)
        entry = {
            "key": key,
            "model": label,
            "status": "ok",
            "disk_mb": round(res["disk_mb"], 2),
            "load_ms": round(res["load_ms"], 1),
            "heap_alloc_mb": round(res["heap_alloc_mb"], 2),
            "heap_objects": res["heap_objects"],
            "load_rss_mb": round(res["load_rss_mb"], 2),
            "peak_rss_mb": round(res["peak_rss_mb"], 2),
            "words_per_sec": round(res["words_per_sec"], 1),
            "ruspellru": s1,
            "multidomain": s2,
            "ruspellgold_subset": s3,
            # Top-level fields verified by release_check.py
            "ruspellru_f1": s1["f1"],
            "multidomain_f1": s2["f1"],
            "broken_rate_pct": max(s1["broken_rate_pct"], s2["broken_rate_pct"]),
        }
        models_out.append(entry)
        if prof == "safe":
            ruspell_env_info = res
        print(
            f"  -> RUSpellRU P={s1['precision']} R={s1['recall']} F1={s1['f1']} Broken={s1['broken_rate_pct']}% | "
            f"Multi P={s2['precision']} R={s2['recall']} F1={s2['f1']} Broken={s2['broken_rate_pct']}% | "
            f"speed={res['words_per_sec']:,.0f} w/s RSS={res['load_rss_mb']:.1f}/{res['peak_rss_mb']:.1f} MB"
        )

    # 4. Run Python rivals in isolated subprocesses (or reuse unchanged external rivals if --reuse-rivals)
    cached_rivals: dict[str, dict] = {}
    if args.reuse_rivals and RESULTS_JSON.exists():
        prev = json.loads(RESULTS_JSON.read_text(encoding="utf-8"))
        for m in prev.get("models", []):
            if m.get("status") == "ok" and m.get("key") not in ("ruspell_safe", "ruspell_balanced", "symspell_same_dict"):
                cached_rivals[m["key"]] = m

    py_rivals = [
        ("noop", all_sources, 60),
        ("symspell_same_dict", all_sources, 120),
        ("symspell_ru50k", all_sources, 120),
        ("hunspell_ru", all_sources, 240),
        ("pyspellchecker", ru_src, 180),  # slow pure-Python Norvig -> run on RUSpellRU (2,008)
        ("autocorrect", all_sources, 240),
    ]
    for key, src_batch, tout in py_rivals:
        if key in cached_rivals:
            print(f"[bench] Reusing cached external rival: {key}")
            models_out.append(cached_rivals[key])
            continue
        print(f"[bench] Running {key} ({len(src_batch)} sentences)...")
        res = run_py_subprocess(key, src_batch, timeout_s=tout)
        if res.get("status") != "ok":
            models_out.append({"key": key, "model": key, "status": res.get("status", "failed"), "note": res.get("error", "")})
            print(f"  -> FAILED: {res.get('error', '')}")
            continue
        preds = res["predictions"]
        s1 = score_predictions(ru_src, ru_gold, preds[:n1])
        s2 = score_predictions(md_src, md_gold, preds[n1 : n1 + n2]) if len(preds) >= n1 + n2 else None
        s3 = score_predictions(rg_src, rg_gold, [preds[n1 + idx] for idx in rg_to_md_idx]) if len(preds) >= n1 + n2 else None
        entry = {
            "key": key,
            "model": res["model"],
            "status": "ok",
            "disk_mb": res["disk_mb"],
            "load_ms": res["load_ms"],
            "load_rss_mb": res["load_rss_mb"],
            "peak_rss_mb": res["peak_rss_mb"],
            "words_per_sec": res["words_per_sec"],
            "ruspellru": s1,
            "multidomain": s2,
            "ruspellgold_subset": s3,
            "ruspellru_f1": s1["f1"],
            "multidomain_f1": s2["f1"] if s2 else None,
            "broken_rate_pct": s1["broken_rate_pct"],
        }
        models_out.append(entry)
        s2_str = f"Multi P={s2['precision']} R={s2['recall']} F1={s2['f1']} Broken={s2['broken_rate_pct']}%" if s2 else "Multi=skipped(slow)"
        print(
            f"  -> RUSpellRU P={s1['precision']} R={s1['recall']} F1={s1['f1']} Broken={s1['broken_rate_pct']}% | "
            f"{s2_str} | speed={res['words_per_sec']:,.0f} w/s RSS={res['peak_rss_mb']:.1f} MB"
        )

    # Record honest JamSpell status on Python 3.12
    models_out.append({
        "key": "jamspell",
        "model": "JamSpell (C++/SWIG)",
        "status": "install_failed",
        "note": "SWIG AssertionError on Python 3.12 (published SAGE ref: RUSpellRU F1 36.9, MultidomainGold F1 28.0)",
    })

    # 5. Statistical Layout & Clean-Text Zero-Harm Suite (>= 2,000 clean sentences)
    layout_suite = build_layout_and_clean_suite(multidomain)
    print(f"[bench] Running Layout Zero-Harm suite ({len(layout_suite['clean_texts'])} clean texts)...")
    clean_res = run_ruspell_subprocess(eval_bin, "safe", "layout", layout_suite["clean_texts"])
    clean_broken_sent = 0
    clean_broken_examples: list[dict] = []
    for orig, pred in zip(layout_suite["clean_texts"], clean_res["predictions"]):
        if orig != pred:
            clean_broken_sent += 1
            if len(clean_broken_examples) < 10:
                clean_broken_examples.append({"input": orig, "output": pred})
    n_clean = len(layout_suite["clean_texts"])
    clean_pct = 100.0 * clean_broken_sent / n_clean
    upper95 = clopper_pearson_upper_95(clean_broken_sent, n_clean)

    en_ru_res = run_ruspell_subprocess(eval_bin, "safe", "layout", [p[0] for p in layout_suite["en_ru_pairs"]])
    en_ru_ok = sum(1 for (_, exp), pred in zip(layout_suite["en_ru_pairs"], en_ru_res["predictions"]) if exp == pred)
    ru_en_res = run_ruspell_subprocess(eval_bin, "safe", "layout", [p[0] for p in layout_suite["ru_en_pairs"]])
    ru_en_ok = sum(1 for (_, exp), pred in zip(layout_suite["ru_en_pairs"], ru_en_res["predictions"]) if exp == pred)

    layout_bench = {
        "en_ru_ok": en_ru_ok,
        "en_ru_total": len(layout_suite["en_ru_pairs"]),
        "en_ru_pct": round(100.0 * en_ru_ok / len(layout_suite["en_ru_pairs"]), 2),
        "ru_en_ok": ru_en_ok,
        "ru_en_total": len(layout_suite["ru_en_pairs"]),
        "ru_en_pct": round(100.0 * ru_en_ok / len(layout_suite["ru_en_pairs"]), 2),
        "clean_sentences": n_clean,
        "clean_words": clean_res["words"],
        "clean_broken_sentences": clean_broken_sent,
        "clean_broken_pct": round(clean_pct, 3),
        "clean_upper_95_pct": round(upper95, 3),
        "words_per_sec": round(clean_res["words_per_sec"], 1),
        "broken_examples": clean_broken_examples,
    }
    print(
        f"  -> Layout EN->RU={en_ru_ok}/{len(layout_suite['en_ru_pairs'])}, RU->EN={ru_en_ok}/{len(layout_suite['ru_en_pairs'])}, "
        f"Clean Broken={clean_broken_sent}/{n_clean} ({clean_pct:.3f}%, 95% upper={upper95:.3f}%), "
        f"speed={clean_res['words_per_sec']:,.0f} w/s"
    )

    # Attach clean_broken_rate_pct to ruspell_safe & ruspell_balanced
    for m in models_out:
        if m["key"] in ("ruspell_safe", "ruspell_balanced"):
            m["clean_broken_rate_pct"] = layout_bench["clean_broken_pct"]

    cpu_model = platform.processor() or "x86_64"
    try:
        for line in Path("/proc/cpuinfo").read_text(encoding="utf-8").splitlines():
            if line.startswith("model name"):
                cpu_model = line.split(":", 1)[1].strip()
                break
    except Exception:
        pass

    report = {
        "date": time.strftime("%Y-%m-%d"),
        "environment": {
            "ruspell_version": ruspell_ver,
            "os": f"{platform.system()} {platform.machine()}",
            "cpu": cpu_model,
            "go_version": go_ver,
            "python_version": platform.python_version(),
            "model_version": ruspell_env_info.get("model_version", ""),
            "unigrams": ruspell_env_info.get("unigrams", 0),
            "valid_words": ruspell_env_info.get("valid_words", 0),
            "delete_keys": ruspell_env_info.get("delete_keys", 0),
            "disk_mb": round(ruspell_env_info.get("disk_mb", 0.0), 2),
            "load_ms": round(ruspell_env_info.get("load_ms", 0.0), 1),
            "heap_alloc_mb": round(ruspell_env_info.get("heap_alloc_mb", 0.0), 2),
            "heap_objects": ruspell_env_info.get("heap_objects", 0),
            "load_rss_mb": round(ruspell_env_info.get("load_rss_mb", 0.0), 2),
            "peak_rss_mb": round(ruspell_env_info.get("peak_rss_mb", 0.0), 2),
        },
        "dataset_overlap": overlap_info,
        "layout_benchmark": layout_bench,
        "models": models_out,
    }

    RESULTS_JSON.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    RESULTS_MD.write_text(render_results_md(report), encoding="utf-8")
    print(f"[bench] Wrote {RESULTS_JSON} and {RESULTS_MD}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
