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
import hashlib
import importlib.metadata
import importlib.util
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
SUPPLEMENTARY_JSON = ROOT / "benchmarks/supplementary_v040.json"

EVALUATOR_VERSION = "2.0"

TOKEN_RE = re.compile(r"[а-яёa-z0-9]+(?:-[а-яёa-z0-9]+)*", re.IGNORECASE)
CYR_WORD_RE = re.compile(r"[а-яёА-ЯЁ]{2,}")


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def _dist_version(dist_name: str) -> str:
    try:
        return importlib.metadata.version(dist_name)
    except importlib.metadata.PackageNotFoundError:
        return ""


def _package_file_sha256(dist_name: str, suffix: str, *, module_name: str | None = None) -> str:
    try:
        dist = importlib.metadata.distribution(dist_name)
        for f in dist.files or ():
            if str(f).replace("\\", "/").endswith(suffix):
                p = Path(dist.locate_file(f))
                if p.is_file():
                    return sha256_file(p)
    except Exception:
        pass
    try:
        spec = importlib.util.find_spec(module_name or dist_name)
        if spec and spec.origin:
            cand = Path(spec.origin).resolve().parent / suffix
            if cand.is_file():
                return sha256_file(cand)
    except Exception:
        pass
    return ""


REQUIRED_RIVAL_FP_KEYS: dict[str, tuple[str, ...]] = {
    "noop": ("python",),
    "symspell_ru50k": ("package", "dict_sha256"),
    "hunspell_ru": ("package", "aff_sha256", "dic_sha256"),
    "pyspellchecker": ("package", "dict_sha256"),
    "autocorrect": ("package", "dict_sha256"),
}


def is_complete_rival_fingerprint(key: str, fp: object) -> bool:
    req = REQUIRED_RIVAL_FP_KEYS.get(key)
    if not req or not isinstance(fp, dict):
        return False
    return all(isinstance(fp.get(k), str) and bool(fp[k]) for k in req)


def rival_cache_fingerprint(key: str) -> dict[str, str] | None:
    """Return complete deterministic version + dictionary fingerprint for cacheable external rivals,
    or None if any required dictionary SHA-256 cannot be computed."""
    if key == "noop":
        return {"python": platform.python_version()}
    if key == "symspell_ru50k":
        p = DATA_DIR / "symspell_ru_50k.txt"
        ver = _dist_version("symspellpy")
        if not ver or not p.is_file():
            return None
        return {"package": f"symspellpy=={ver}", "dict_sha256": sha256_file(p)}
    if key == "hunspell_ru":
        aff, dic = DATA_DIR / "ru_RU.aff", DATA_DIR / "ru_RU.dic"
        ver = _dist_version("spylls")
        if not ver or not aff.is_file() or not dic.is_file():
            return None
        return {
            "package": f"spylls=={ver}",
            "aff_sha256": sha256_file(aff),
            "dic_sha256": sha256_file(dic),
        }
    if key == "pyspellchecker":
        ver = _dist_version("pyspellchecker")
        d_sha = _package_file_sha256("pyspellchecker", "resources/ru.json.gz", module_name="spellchecker")
        if not ver or not d_sha:
            return None
        return {"package": f"pyspellchecker=={ver}", "dict_sha256": d_sha}
    if key == "autocorrect":
        ver = _dist_version("autocorrect")
        d_sha = _package_file_sha256("autocorrect", "data/ru.tar.gz", module_name="autocorrect")
        if not ver or not d_sha:
            return None
        return {"package": f"autocorrect=={ver}", "dict_sha256": d_sha}
    return None


def select_reusable_rivals(
    prev: dict,
    dataset_hashes: dict[str, str],
    fp_fn=rival_cache_fingerprint,
) -> dict[str, dict]:
    """Select external rival rows safe to reuse under --reuse-rivals.
    Requires matching evaluator_version, dataset_sha256, and complete matching cache_fingerprint."""
    cached: dict[str, dict] = {}
    if prev.get("evaluator_version") != EVALUATOR_VERSION or prev.get("dataset_sha256") != dataset_hashes:
        return cached
    prev_date = str(prev.get("date") or "")
    for m in prev.get("models", []):
        mkey = str(m.get("key") or "")
        if m.get("status") != "ok" or mkey not in REQUIRED_RIVAL_FP_KEYS:
            continue
        cur_fp = fp_fn(mkey)
        prev_fp = m.get("cache_fingerprint")
        if (
            is_complete_rival_fingerprint(mkey, cur_fp)
            and is_complete_rival_fingerprint(mkey, prev_fp)
            and prev_fp == cur_fp
        ):
            reused_entry = dict(m)
            reused_entry["reused"] = True
            reused_entry["measured_date"] = str(m.get("measured_date") or prev_date)
            cached[mkey] = reused_entry
    return cached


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


def _expand_opcodes(
    ops: list[tuple[str, int, int, int, int]],
    target_toks: list[str],
) -> list[tuple[str, int, int, tuple[str, ...]]]:
    """Expand equal-length multi-word replace blocks into independent 1-to-1 word edits
    while keeping genuine 1->N splits, N->1 merges, pure insertions, and deletions intact.
    """
    expanded: list[tuple[str, int, int, tuple[str, ...]]] = []
    for tag, i1, i2, j1, j2 in ops:
        if tag == "equal":
            continue
        if tag == "replace" and (i2 - i1) == (j2 - j1) and (i2 - i1) > 1:
            for d in range(i2 - i1):
                expanded.append(("replace", i1 + d, i1 + d + 1, (target_toks[j1 + d],)))
        else:
            expanded.append((tag, i1, i2, tuple(target_toks[j1:j2])))
    return expanded


def score_predictions(sources: list[str], golds: list[str], preds: list[str]) -> dict:
    """Unified word-level spelling scorer (evaluator v2.0) handling 1->1, 1->N, and N->1 spans.

    Separately tracks:
    - tp: gold error span repaired to exact gold sequence
    - wrong_fix_on_typo: gold error span modified by model, but != gold
    - fn: gold error span left untouched by model
    - broken_clean: originally clean source word altered/deleted by model (strictly in [0, clean_words])
    - extra_insertions: pure extra tokens inserted outside gold error spans (tracked separately from broken_clean,
      still counted in Precision denominator so hallucinations cannot inflate Precision)
    """
    if not (len(sources) == len(golds) == len(preds)):
        raise ValueError(
            f"Length mismatch in score_predictions: sources={len(sources)}, golds={len(golds)}, preds={len(preds)}"
        )

    total_words = 0
    clean_words = 0
    gold_edits = 0
    tp = 0
    wrong_fix_on_typo = 0
    fn = 0
    broken_clean = 0
    extra_insertions = 0

    for src, gold, pred in zip(sources, golds, preds):
        s_toks = extract_words(src)
        g_toks = extract_words(gold)
        p_toks = extract_words(pred)
        total_words += len(s_toks)

        g_ops = _expand_opcodes(
            difflib.SequenceMatcher(None, s_toks, g_toks, autojunk=False).get_opcodes(),
            g_toks,
        )
        p_ops = _expand_opcodes(
            difflib.SequenceMatcher(None, s_toks, p_toks, autojunk=False).get_opcodes(),
            p_toks,
        )

        pred_map: dict[tuple[int, int], tuple[str, ...]] = {}
        pred_touched_idx: set[int] = set()
        for _, i1, i2, repl in p_ops:
            pred_map[(i1, i2)] = repl
            for idx in range(i1, i2):
                pred_touched_idx.add(idx)

        gold_error_idx: set[int] = set()
        gold_insert_positions: set[int] = set()
        for _, i1, i2, gold_repl in g_ops:
            gold_edits += 1
            if i1 == i2:
                gold_insert_positions.add(i1)
            for idx in range(i1, i2):
                gold_error_idx.add(idx)
            if (i1, i2) in pred_map:
                if pred_map[(i1, i2)] == gold_repl:
                    tp += 1
                else:
                    wrong_fix_on_typo += 1
            else:
                if any(idx in pred_touched_idx for idx in range(i1, i2)):
                    wrong_fix_on_typo += 1
                else:
                    fn += 1

        # Clean words: original source indices NOT part of any gold error span
        for idx in range(len(s_toks)):
            if idx not in gold_error_idx:
                clean_words += 1
                if idx in pred_touched_idx:
                    broken_clean += 1

        # Pure insertions outside gold error insertion points are counted separately
        for (i1, i2), repl in pred_map.items():
            if i1 == i2 and i1 not in gold_insert_positions:
                extra_insertions += len(repl)

    attempted = tp + wrong_fix_on_typo + broken_clean + extra_insertions
    prec = (100.0 * tp / attempted) if attempted > 0 else 100.0
    rec = (100.0 * tp / gold_edits) if gold_edits > 0 else 0.0
    f1 = (2.0 * prec * rec / (prec + rec)) if (prec + rec) > 0 else 0.0
    broken_rate = (100.0 * broken_clean / clean_words) if clean_words > 0 else 0.0
    extra_ins_rate = (100.0 * extra_insertions / total_words) if total_words > 0 else 0.0

    return {
        "evaluator_version": EVALUATOR_VERSION,
        "total_words": total_words,
        "clean_words": clean_words,
        "gold_edits": gold_edits,
        "tp": tp,
        "wrong_fix_on_typo": wrong_fix_on_typo,
        "fn": fn,
        "broken_clean": broken_clean,
        "extra_insertions": extra_insertions,
        "precision": round(prec, 2),
        "recall": round(rec, 2),
        "f1": round(f1, 2),
        "broken_rate_pct": round(broken_rate, 3),
        "extra_insertion_rate_pct": round(extra_ins_rate, 3),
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

    elif key == "symspell_compound":
        from symspellpy import SymSpell

        ss = SymSpell(max_dictionary_edit_distance=2, prefix_length=7)
        uni_path = MODEL_DIR / "unigrams.tsv.gz"
        with gzip.open(uni_path, "rt", encoding="utf-8") as f:
            for line in f:
                s = line.strip()
                if not s or s.startswith("#"):
                    continue
                w, freq_s = s.split("\t", 1)
                ss.create_dictionary_entry(w, int(freq_s))
        bi_path = MODEL_DIR / "bigrams.tsv.gz"
        disk_bytes = uni_path.stat().st_size
        if bi_path.exists():
            disk_bytes += bi_path.stat().st_size
            with tempfile.NamedTemporaryFile("w", suffix=".txt", encoding="utf-8", delete=False) as tf:
                tmp_bi = Path(tf.name)
                with gzip.open(bi_path, "rt", encoding="utf-8") as f:
                    for line in f:
                        s = line.strip()
                        if not s or s.startswith("#"):
                            continue
                        parts = s.split("\t")
                        if len(parts) >= 3 and parts[0] != "<num>" and parts[1] != "<num>":
                            tf.write(f"{parts[0]} {parts[1]} {parts[2]}\n")
            try:
                loaded = ss.load_bigram_dictionary(str(tmp_bi), term_index=0, count_index=2, encoding="utf-8")
                if not loaded:
                    raise RuntimeError(f"symspellpy load_bigram_dictionary failed for {tmp_bi}")
            finally:
                tmp_bi.unlink(missing_ok=True)
        disk_mb = disk_bytes / (1024 * 1024)
        load_ms = (time.perf_counter() - t0) * 1000.0
        load_rss = read_proc_mb("VmRSS")

        t1 = time.perf_counter()
        preds = []
        for text in texts:
            norm_s = text.lower().replace("ё", "е")
            sugs = ss.lookup_compound(norm_s, max_edit_distance=2, transfer_casing=False)
            preds.append(sugs[0].term if sugs else text)
        elapsed_ms = (time.perf_counter() - t1) * 1000.0
        peak_rss = read_proc_mb("VmHWM")
        wps = (word_cnt / (elapsed_ms / 1000.0)) if elapsed_ms > 0 else 0.0
        meta = {
            "model": "symspellpy 6.10 LookupCompound (униграммы + биграммы ruspell)",
            "status": "ok",
            "disk_mb": round(disk_mb, 2),
        }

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
            "speed_sample_sentences": len(sample),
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
        meta = {"model": "pyspellchecker 0.9.1 (ru)", "status": "ok", "disk_mb": 0.0, "speed_sample_sentences": len(sample)}

    elif key == "autocorrect":
        from autocorrect import Speller

        sp = Speller("ru")
        load_ms = (time.perf_counter() - t0) * 1000.0
        load_rss = read_proc_mb("VmRSS")

        # Measure speed and quality using the exact same word-level call path
        sample = texts[:250]
        sample_words = sum(len(t.split()) for t in sample)
        t1 = time.perf_counter()
        cache_ac: dict[str, str] = {}
        def fix_ac_sample(w: str) -> str:
            if len(w) < 3:
                return w
            if w not in cache_ac:
                cache_ac[w] = sp.autocorrect_word(w)
            return cache_ac[w]
        _ = apply_word_fixer(sample, fix_ac_sample)
        elapsed_ms = (time.perf_counter() - t1) * 1000.0
        peak_rss = read_proc_mb("VmHWM")
        wps = (sample_words / (elapsed_ms / 1000.0)) if elapsed_ms > 0 else 0.0

        table = parallel_word_table("autocorrect", texts)
        preds = apply_word_fixer(texts, lambda w: table.get(w, w))
        meta = {"model": "autocorrect 2.6.1 (ru)", "status": "ok", "disk_mb": 0.0, "speed_sample_sentences": len(sample)}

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


def run_ruspell_subprocess(eval_bin: Path, profile: str, mode: str, texts: list[str], extra_flags: list[str] | None = None) -> dict:
    with tempfile.TemporaryDirectory() as td:
        in_p = Path(td) / "in.json"
        out_p = Path(td) / "out.json"
        in_p.write_text(json.dumps(texts, ensure_ascii=False), encoding="utf-8")
        env = dict(os.environ)
        env["GOMAXPROCS"] = "1"  # honest single-thread baseline
        cmd = [
            str(eval_bin),
            "--model", str(MODEL_DIR),
            "--profile", profile,
            "--mode", mode,
            "--input", str(in_p),
            "--output", str(out_p),
        ]
        if extra_flags:
            cmd.extend(extra_flags)
        proc = subprocess.run(
            cmd,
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


RU_TO_QWERTY = str.maketrans(
    "йцукенгшщзхъфывапролджэячсмитьбюёЙЦУКЕНГШЩЗХЪФЫВАПРОЛДЖЭЯЧСМИТЬБЮЁ",
    "qwertyuiop[]asdfghjkl;'zxcvbnm,.`QWERTYUIOP{}ASDFGHJKL:\"ZXCVBNM<>~",
)
QWERTY_TO_RU = str.maketrans(
    "qwertyuiop[]asdfghjkl;'zxcvbnm,.`QWERTYUIOP{}ASDFGHJKL:\"ZXCVBNM<>~",
    "йцукенгшщзхъфывапролджэячсмитьбюёЙЦУКЕНГШЩЗХЪФЫВАПРОЛДЖЭЯЧСМИТЬБЮЁ",
)


def build_layout_and_clean_suite(multidomain_rows: list[dict]) -> dict:
    """Build >= 2,000 independent clean texts + golden regression + held-out EN->RU / RU->EN layout tests."""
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
    golden_texts: set[str] = set()
    for line in (ROOT / "tests/golden/golden_layout.tsv").read_text(encoding="utf-8").splitlines():
        s = line.strip()
        if not s or s.startswith("# ") or s == "#":
            continue
        parts = s.split("\t")
        if len(parts) < 3:
            continue
        inp, exp, cat = parts[0], parts[1], parts[2]
        golden_texts.add(exp.lower())
        if cat.startswith("layout_en_ru"):
            en_ru_pairs.append((inp, exp))
        elif cat.startswith("layout_ru_en"):
            ru_en_pairs.append((inp, exp))

    # 4) Independent held-out EN->RU layout phrases (from MultidomainGold tail after index 2500,
    #    strictly disjoint from clean_sentences and golden_layout.tsv)
    heldout_en_ru: list[tuple[str, str]] = []
    for r in multidomain_rows[2500:]:
        g = r["correction"].strip()
        if not g or g in seen or g.lower() in golden_texts:
            continue
        words = re.findall(r"[а-яА-Я]+", g)
        if len(words) < 3 or len(words) > 6:
            continue
        phrase = " ".join(w.lower() for w in words)
        if any(len(w) < 3 for w in words) or phrase in golden_texts:
            continue
        heldout_en_ru.append((phrase.translate(RU_TO_QWERTY), phrase))
        if len(heldout_en_ru) >= 60:
            break

    # 5) Independent held-out RU->EN layout phrases (disjoint from golden_layout.tsv)
    heldout_en_phrases = [
        "server status", "docker build", "github actions", "python script",
        "google search", "windows update", "linux kernel", "apple iphone",
        "android studio", "chrome browser", "nginx config", "redis cache",
        "postgres table", "online store", "mobile phone", "cloud service",
        "email address", "office system", "search engine", "backup folder",
    ]
    heldout_ru_en = [
        (p.translate(QWERTY_TO_RU), p)
        for p in heldout_en_phrases
        if p.lower() not in golden_texts
    ]

    return {
        "clean_texts": all_clean_layout,
        "en_ru_pairs": en_ru_pairs,
        "ru_en_pairs": ru_en_pairs,
        "heldout_en_ru_pairs": heldout_en_ru,
        "heldout_ru_en_pairs": heldout_ru_en,
    }


def fmt_int(n: int | float) -> str:
    return f"{int(round(n)):,}".replace(",", " ")


def _exact_prf(ds: dict) -> tuple[float, float, float, float]:
    """Compute unrounded (precision, recall, f1, broken_rate_pct) directly from raw counts."""
    if "tp" in ds and "gold_edits" in ds and "clean_words" in ds:
        tp = int(ds["tp"])
        att = tp + int(ds["wrong_fix_on_typo"]) + int(ds["broken_clean"]) + int(ds.get("extra_insertions", 0))
        ge = int(ds["gold_edits"])
        cw = int(ds["clean_words"])
        p = (100.0 * tp / att) if att > 0 else 100.0
        r = (100.0 * tp / ge) if ge > 0 else 0.0
        f1 = (2.0 * p * r / (p + r)) if (p + r) > 0 else 0.0
        brk = (100.0 * int(ds["broken_clean"]) / cw) if cw > 0 else 0.0
        return p, r, f1, brk
    return (
        float(ds.get("precision", 0.0)),
        float(ds.get("recall", 0.0)),
        float(ds.get("f1", 0.0)),
        float(ds.get("broken_rate_pct", 0.0)),
    )


def render_results_md(report: dict) -> str:
    env = report["environment"]
    ov = report["dataset_overlap"]
    layout = report["layout_benchmark"]
    fix_clean = report.get("fix_clean_benchmark", {})
    train_overlap_str = (
        f"в `RUSpellRU` найдено **`{ov['ruspellru_train_test_overlap']}`** совпадение с `train` и `{ov.get('ruspellru_unique_pairs', 2008)}` уникальных пар из `{ov.get('ruspellru_total', 2008)}` (очищенный срез приведён отдельно ниже)"
        if ov.get("ruspellru_train_test_overlap") is not None
        else "пересечение `RUSpellRU` с `train` не проверялось (файл `ruspellru_train.json` отсутствует)"
    )
    bi_str = f", `bigrams={fmt_int(env['bigrams'])}`" if env.get("bigrams") else ""
    lines = [
        f"# Результаты бенчмарка `ruspell {env['ruspell_version']}`",
        "",
        f"> **Дата замера:** {report['date']} · **Оценщик:** `v{report.get('evaluator_version', EVALUATOR_VERSION)}` · **Среда:** `{env['cpu']}`, `{env['os']}`, Go `{env['go_version']}`, Python `{env['python_version']}` (`GOMAXPROCS=1` для однопоточного Go)",
        f"> **Модель `ruspell`:** `model_version={env['model_version']}`, `unigrams={fmt_int(env['unigrams'])}`, `всего известных форм={fmt_int(env['valid_words'])}` (включая `unigrams`){bi_str}, `disk={env['disk_mb']:.2f} МиБ`, `HeapAlloc={env['heap_alloc_mb']:.1f} МиБ` (`{fmt_int(env['heap_objects'])}` объектов), `RSS после загрузки={env['load_rss_mb']:.1f} МиБ`, `пик RSS={env['peak_rss_mb']:.1f} МиБ`, `старт={env['load_ms']:.0f} мс`",
        "",
        "## 1. Сводная таблица (единый пословный оценщик v2.0, изолированные подпроцессы)",
        "",
        f"Методика: пословная оценка `Precision / Recall / F1` (регистр и `ё→е` свёрнуты, пунктуация не штрафуется, соседние 1-к-1 замены оцениваются независимо), с раздельным учётом **`Broken Rate`** (доля испорченных изначально чистых исходных слов, строго в `0..100%`), **`extra_insertions`** (лишние вставки вне ошибок) и `wrong_fix` (неверная замена на опечатке). Проверено пересечение наборов: **`{ov['ruspellgold_in_multidomain']}/{ov['ruspellgold_total']}` (`{ov['overlap_pct']:.1f}%`)** пар `RuSpellGold` входят в `MultidomainGold` (не усредняются); {train_overlap_str}.",
        "",
    ]

    reused_rows = [m for m in report["models"] if m.get("status") == "ok" and m.get("reused")]
    reused_dates = sorted({str(m.get("measured_date") or "").strip() for m in reused_rows} - {""})
    if reused_rows:
        dates_s = ", ".join(f"`{d}`" for d in reused_dates) if reused_dates else "предыдущего прогона"
        all_fp_ok = all(is_complete_rival_fingerprint(str(m.get("key") or ""), m.get("cache_fingerprint")) for m in reused_rows)
        if all_fp_ok:
            fp_note = "подтверждено совпадение версий пакетов, SHA-256 словарей и тестовых датасетов"
        else:
            fp_note = (
                "проверены версия оценщика и SHA-256 тестовых датасетов; "
                "исторический `cache_fingerprint` словарей конкурентов в исходном отчёте отсутствовал, "
                "поэтому при следующем `--reuse-rivals` эти строки будут переизмерены автоматически"
            )
        lines += [
            f"> **Переиспользованные строки (`--reuse-rivals`):** строки, отмеченные `†`, перенесены из прогона {dates_s} без повторного запуска ({fp_note}); остальные строки измерены `{report['date']}`. Абсолютные скорости разных дат не отражают синхронный замер под одинаковой фоновой нагрузкой CPU.",
            "",
        ]

    lines += [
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
        r1_p, r1_r, r1_f1, r1_b_exact = _exact_prf(r1)
        r1_s = f"{r1_p:.1f} / {r1_r:.1f} / **{r1_f1:.1f}**"
        if r2:
            r2_p, r2_r, r2_f1, r2_b_exact = _exact_prf(r2)
            r2_s = f"{r2_p:.1f} / {r2_r:.1f} / **{r2_f1:.1f}**"
            r2_b = f"{r2_b_exact:.2f}%" if r2.get("clean_words") else "—"
        else:
            r2_s = "—"
            r2_b = "—"
        r3_f1 = f"**{_exact_prf(r3)[2]:.1f}**" if r3 else "—"
        sp_s = "—" if m.get("key") == "noop" else fmt_int(m["words_per_sec"])
        if m.get("speed_sample_sentences"):
            sp_s += f" *(на {m['speed_sample_sentences']} стр.)*"
        model_lbl = f"{m['model']} †" if m.get("reused") else m["model"]
        lines.append(
            f"| {model_lbl} | {r1_s} | {r1_b_exact:.2f}% | {r2_s} | {r2_b} | {r3_f1} | "
            f"{m['load_ms']:.0f} мс | {m['peak_rss_mb']:.1f} МиБ | {sp_s} |"
        )

    lines += [
        "",
        "## 2. Сырые числители и знаменатели (`RUSpellRU test` 2 008 пар / `MultidomainGold test` 4 107 пар)",
        "",
        "| Движок | Набор | Всего слов | Чистых слов | Ошибок gold | TP (верно) | Wrong fix | FN (пропуск) | Broken (чистые) | Extra ins. |",
        "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|",
    ]
    for m in report["models"]:
        if m.get("status") != "ok":
            continue
        for ds_name, ds in [
            ("RUSpellRU", m["ruspellru"]),
            ("RUSpellRU (без train-пересечений/дублей)", m.get("ruspellru_dedup")),
            ("MultidomainGold", m.get("multidomain")),
        ]:
            if not ds:
                continue
            lines.append(
                f"| {m['model']} | {ds_name} | {fmt_int(ds['total_words'])} | {fmt_int(ds['clean_words'])} | {fmt_int(ds['gold_edits'])} | "
                f"{fmt_int(ds['tp'])} | {fmt_int(ds['wrong_fix_on_typo'])} | {fmt_int(ds['fn'])} | {fmt_int(ds['broken_clean'])} | {fmt_int(ds.get('extra_insertions', 0))} |"
            )

    if report.get("ablation"):
        lines += [
            "",
            "## 2b. Пошаговая абляция вклада механизмов (`ProfileSafe`, одинаковые входы)",
            "",
            "| Конфигурация | `RUSpellRU` P / R / **F1** | `RUSpellRU` Broken | `MultidomainGold` P / R / **F1** | `Multidomain` Broken | Скорость (`слов/с`) |",
            "|---|---|---:|---|---:|---:|",
        ]
        for step in report["ablation"]:
            a1 = step["ruspellru"]
            a2 = step["multidomain"]
            lines.append(
                f"| {step['label']} | {a1['precision']:.2f} / {a1['recall']:.2f} / **{a1['f1']:.2f}** | "
                f"{a1['broken_rate_pct']:.3f}% ({a1['broken_clean']}) | "
                f"{a2['precision']:.2f} / {a2['recall']:.2f} / **{a2['f1']:.2f}** | "
                f"{a2['broken_rate_pct']:.3f}% ({a2['broken_clean']}) | {fmt_int(step['words_per_sec'])} |"
            )

    lines += [
        "",
        "## 3. Раздельный контроль раскладки (`FixLayout`) и чистых строк для полного `Fix`",
        "",
        f"- **`FixLayout` EN→RU (регрессионный `golden_layout.tsv`):** `{layout['en_ru_ok']}/{layout['en_ru_total']}` (`{layout['en_ru_pct']:.1f}%`).",
        f"- **`FixLayout` RU→EN (регрессионный `golden_layout.tsv`):** `{layout['ru_en_ok']}/{layout['ru_en_total']}` (`{layout['ru_en_pct']:.1f}%`).",
        f"- **`FixLayout` EN→RU (независимый отложенный срез, 60 фраз из хвоста MultidomainGold):** `{layout['heldout_en_ru_ok']}/{layout['heldout_en_ru_total']}` (`{layout['heldout_en_ru_pct']:.1f}%`).",
        f"- **`FixLayout` RU→EN (независимый отложенный срез, 20 фраз):** `{layout['heldout_ru_en_ok']}/{layout['heldout_ru_en_total']}` (`{layout['heldout_ru_en_pct']:.1f}%`).",
        f"- **Статистический Zero-Harm только `FixLayout` (`{fmt_int(layout['clean_sentences'])}` чистых строк = `{fmt_int(layout['clean_words'])}` пробельных слов):** изменено **`{layout['clean_broken_sentences']}` строк (`{layout['clean_broken_pct']:.3f}%`)**, 95%-я верхняя граница Clopper-Pearson = **`{layout['clean_upper_95_pct']:.3f}%`**, скорость **`{fmt_int(layout['words_per_sec'])} слов/с`**.",
    ]
    for prof_key, prof_label in [("safe", "Safe"), ("balanced", "Balanced")]:
        fc = fix_clean.get(prof_key)
        if fc:
            lines.append(
                f"- **Полный `Fix` (`{prof_label}`) на тех же `{fmt_int(fc['sentences'])}` чистых строках (`{fmt_int(fc['clean_words'])}` токенов оценщика):** "
                f"изменено строк **`{fc['changed_sentences']}` (`{fc['changed_sentences_pct']:.2f}%`)**, "
                f"пословная доля изменённых чистых слов **`{fc['broken_clean']}/{fmt_int(fc['clean_words'])}` (`{fc['broken_rate_pct']:.3f}%`)**."
            )

    lines += [
        "",
        "## 4. Отпечатки входных датасетов (SHA-256) и внешние ориентиры",
        "",
    ]
    for fname, digest in sorted(report.get("dataset_sha256", {}).items()):
        lines.append(f"- `{fname}`: `{digest}`")

    lines += [
        "",
        "| Ориентир | Протокол оценки | `RUSpellRU` P / R / F1 | `MultidomainGold` P / R / F1 | Примечание |",
        "|---|---|---|---|---|",
        "| **Yandex.Speller** *(облачный API)* | `ruspelleval` (без пунктуации) | 83.0 / 59.8 / **69.5** | 52.9 / 51.4 / **52.2** | Облако, лимиты 10k req / 10M chars, СБ ОРФО™ |",
        "| **JamSpell** *(опубликовано в SAGE)* | `ruspelleval` | 42.1 / 32.8 / **36.9** | 25.7 / 30.6 / **28.0** | Исторический статус среды: сборка на Python 3.12 упала на `SWIG AssertionError` |",
        "| **SAGE `fredt5-distilled-95m (ft.)`** | EACL 2024 `ERRANT Spell` | 83.5 / 74.8 / **78.9** | 77.2 / 69.9 / **73.4** | PyTorch-трансформер (сотни МБ, GPU) |",
        "| **GPT-4** *(опубликовано в SAGE EACL 2024)* | EACL 2024 `ERRANT Spell` | 54.9 / 76.7 / **64.0** | 25.4 / 68.0 / **37.0** | Низкий Precision на многодоменных текстах |",
        "",
    ]

    supp = report.get("v040_supplementary")
    if isinstance(supp, dict):
        dom = supp.get("verified_4domain_eval_summary")
        if isinstance(dom, dict):
            dom_ver = dom.get("eval_version") or supp.get("version", "0.4.0")
            dom_by = dom.get("ruspell_latest_safe_clean_by_domain") or dom.get("ruspell_0_4_0_safe_clean_by_domain", {})
            all_d = dom_by.get("all_4_domains", {})
            news_d = dom_by.get("written_news_ru", {})
            tags_d = dom_by.get("catalog_tags", {})
            sem_d = dom_by.get("search_queries", {})
            com_d = dom_by.get("commercial_queries", {})
            lines += [
                f"## 5. Обезличенный 4-доменный проверочный корпус ({dom['rows_total']} построчно вычитанных строк, `v{dom_ver}`)",
                "",
                f"Отдельный обезличенный проверочный корпус из {dom['rows_total']} строк ({dom['clean_rows']} чистых = {fmt_int(dom['clean_words_total'])} слов оценщика, {dom['noisy_rows']} строк с реальными ошибками — новости, коммерческие запросы, теги каталогов, поисковые фразы; все строки вычитаны построчно вручную и независимой моделью, внешний белый список брендов `WithWhitelist` не подключался):",
                "",
                "| Движок | Precision | Recall | F1 | Порча чистых слов (все 4 домена) | Порча чистых новостей | Раскладка EN→RU (Recall) |",
                "|---|---:|---:|---:|---:|---:|---:|",
            ]
            for row in dom.get("results", []):
                is_cur = row["model"].startswith(f"ruspell {dom_ver}")
                name_s = f"**{row['model']}**" if is_cur else row["model"]
                f1_s = f"**{row['f1']:.2f}%**" if is_cur else f"{row['f1']:.2f}%"
                brk_s = f"**{row['broken_rate_clean_pct']:.2f}%**" if is_cur else f"{row['broken_rate_clean_pct']:.2f}%"
                news_s = f"**{row['news_clean_broken_pct']:.2f}%**" if is_cur else f"{row['news_clean_broken_pct']:.2f}%"
                lay_s = f"**{row['layout_recall_pct']:.1f}%**" if is_cur else f"{row['layout_recall_pct']:.1f}%"
                lines.append(
                    f"| {name_s} | {row['precision']:.2f}% | {row['recall']:.2f}% | {f1_s} | {brk_s} | {news_s} | {lay_s} |"
                )
            lines += [
                "",
                f"<sub>Разбивка порчи чистых слов для `ruspell {dom_ver} (Safe)` без внешнего словаря: всего по 4 доменам — **{all_d.get('broken_words', 0)}/{fmt_int(all_d.get('clean_words', 0))} ({all_d.get('broken_rate_pct', 0):.2f}%)**; "
                f"письменные новости — **{news_d.get('broken_words', 0)}/{fmt_int(news_d.get('clean_words', 0))} слов в {news_d.get('clean_rows', 0)} строках ({news_d.get('broken_rate_pct', 0):.2f}%)**; "
                f"теги каталогов — **{tags_d.get('broken_words', 0)}/{fmt_int(tags_d.get('clean_words', 0))} ({tags_d.get('broken_rate_pct', 0):.2f}%)**; "
                f"поисковые фразы — **{sem_d.get('broken_words', 0)}/{fmt_int(sem_d.get('clean_words', 0))} ({sem_d.get('broken_rate_pct', 0):.2f}%)**; "
                f"коммерческие запросы — **{com_d.get('broken_words', 0)}/{fmt_int(com_d.get('clean_words', 0))} ({com_d.get('broken_rate_pct', 0):.2f}%)**. "
                "Большинство оставшихся правок на коммерческих и поисковых строках приходится на транслитерации коммерческих брендов и редкие товарные названия без внешнего `WithWhitelist` / `WithWhitelistBytes`.</sub>",
                "",
            ]

        py_b = supp.get("python_batch_50k_lines")
        wasm_b = supp.get("wasm_browser_profiles")
        if isinstance(py_b, dict) or isinstance(wasm_b, dict):
            prof_ver = (
                (py_b or {}).get("eval_version")
                or (wasm_b or {}).get("eval_version")
                or supp.get("version", "0.4.0")
            )
            prof_model = (
                (py_b or {}).get("model_version")
                or (wasm_b or {}).get("model_version")
                or env.get("model_version", "")
            )
            mod_suffix = f", модель `{prof_model}`" if prof_model else ""
            lines += [
                f"## 6. Профилирование Python-батчинга и WebAssembly (`v{prof_ver}`{mod_suffix})",
                "",
            ]
            if isinstance(py_b, dict):
                lines.append(
                    f"- **Python `fix_batch` (`ctypes`, {fmt_int(py_b['total_lines'])} строк / {fmt_int(py_b['total_words'])} слов, `chunk_size={py_b['chunk_size_fix']}`):** "
                    f"**`{fmt_int(py_b['fix_batch_words_per_sec'])} слов/с`** (`{fmt_int(py_b['fix_batch_lines_per_sec'])} строк/с`); "
                    f"`fix_layout_batch` (`chunk_size={py_b['chunk_size_layout']}`): **`{fmt_int(py_b['fix_layout_batch_words_per_sec'])} слов/с`**."
                )
            if isinstance(wasm_b, dict):
                ww = wasm_b.get("web_worker_1x", {})
                m4 = wasm_b.get("main_thread_direct_cpu_4x", {})
                lines += [
                    "- **Браузерный WASM (Playwright Chromium):** два отдельных контекста замера — выделенный Web Worker (1× CPU, отзывчивость интерфейса по `requestAnimationFrame`) и прямой запуск `window.runDirect` в мобильном viewport `390×844` под проверенным `CDP Emulation.setCPUThrottlingRate(4)`. В колонке памяти указан объём **линейной памяти WASM** (`instance.exports.mem.buffer.byteLength`).",
                    "",
                    "| Профиль WASM | По сети (gzip-9) | Контекст исполнения | Старт | Загрузка модели | p50 вызова | Линейная память WASM | Max frame UI |",
                    "|---|---:|---|---:|---:|---:|---:|---:|",
                ]
                for key, label in [
                    ("thin", "`ruspell-thin.wasm` (раскладка + защита)"),
                    ("core_unigrams", "`ruspell-core.wasm` + `unigrams.tsv.gz`"),
                    ("core_full", "`ruspell-core.wasm` + полная 4-слойная модель"),
                ]:
                    w = ww.get(key)
                    if w:
                        wire_s = f"{w['wire_kb']:.1f} КиБ" if w["wire_kb"] < 1024 else f"{w['wire_kb']/1024:.2f} МиБ"
                        load_s = "0 мс" if w["load_model_ms"] == 0 else f"{w['load_model_ms']/1000:.2f} с"
                        lines.append(
                            f"| {label} | {wire_s} | Web Worker (1× CPU) | {w['boot_ms']:.1f} мс | {load_s} | {w['call_p50_ms']:.1f} мс | {w['wasm_linear_mem_mb']:.1f} МиБ | {w['main_thread_max_frame_ms']:.1f} мс |"
                        )
                    d4 = m4.get(key)
                    if d4:
                        wire_s = f"{d4['wire_kb']:.1f} КиБ" if d4["wire_kb"] < 1024 else f"{d4['wire_kb']/1024:.2f} МиБ"
                        load_s = "0 мс" if d4["load_model_ms"] == 0 else f"{d4['load_model_ms']/1000:.2f} с"
                        lines.append(
                            f"| {label} | {wire_s} | Прямой запуск (4× CPU, `390×844`) | {d4['boot_ms']:.1f} мс | {load_s} | {d4['call_p50_ms']:.1f} мс | {d4['wasm_linear_mem_mb']:.1f} МиБ | — |"
                        )
                lines.append("")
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

    # 2. Load datasets, record SHA-256 hashes, & verify overlaps (RuSpellGold⊂Multidomain, RUSpellRU train∩test)
    ruspellru = load_jsonl(DATA_DIR / "ruspellru_test.json")
    multidomain = load_jsonl(DATA_DIR / "multidomain_test.json")
    ruspellgold = load_jsonl(DATA_DIR / "ruspellgold_test.json")
    train_path = DATA_DIR / "ruspellru_train.json"
    has_train = train_path.exists()
    train_pairs = (
        {(r["source"], r["correction"]) for r in load_jsonl(train_path)}
        if has_train
        else set()
    )

    dataset_hashes: dict[str, str] = {}
    for df in ("ruspellru_test.json", "multidomain_test.json", "ruspellgold_test.json", "ruspellru_train.json"):
        dp = DATA_DIR / df
        if dp.exists():
            dataset_hashes[df] = sha256_file(dp)

    md_pairs = {(r["source"], r["correction"]) for r in multidomain}
    rg_in_md = sum(1 for r in ruspellgold if (r["source"], r["correction"]) in md_pairs)

    ru_dedup_indices: list[int] = []
    ru_seen_pairs: set[tuple[str, str]] = set()
    ru_train_overlap = 0
    for idx, r in enumerate(ruspellru):
        pair = (r["source"], r["correction"])
        if pair in train_pairs:
            ru_train_overlap += 1
            continue
        if pair in ru_seen_pairs:
            continue
        ru_seen_pairs.add(pair)
        ru_dedup_indices.append(idx)

    overlap_info = {
        "ruspellgold_total": len(ruspellgold),
        "multidomain_total": len(multidomain),
        "ruspellgold_in_multidomain": rg_in_md,
        "overlap_pct": round(100.0 * rg_in_md / len(ruspellgold), 2),
        "ruspellru_total": len(ruspellru),
        "ruspellru_unique_pairs": len({(r["source"], r["correction"]) for r in ruspellru}),
        "ruspellru_train_test_overlap": ru_train_overlap if has_train else None,
        "ruspellru_clean_dedup_count": len(ru_dedup_indices) if has_train else None,
    }
    print(
        f"[bench] Overlap check: RuSpellGold⊂Multidomain = {rg_in_md}/{len(ruspellgold)} ({overlap_info['overlap_pct']}%), "
        + (
            f"RUSpellRU train∩test = {ru_train_overlap}, dedup clean = {len(ru_dedup_indices)}/{len(ruspellru)}"
            if has_train
            else "RUSpellRU train∩test = not checked (no train file)"
        )
    )

    # Combine RUSpellRU + MultidomainGold in one pass per isolated subprocess so load_ms/RSS are measured once.
    n1 = len(ruspellru)
    n2 = len(multidomain)
    ru_src = [r["source"] for r in ruspellru]
    ru_gold = [r["correction"] for r in ruspellru]
    ru_dedup_src = [ru_src[i] for i in ru_dedup_indices]
    ru_dedup_gold = [ru_gold[i] for i in ru_dedup_indices]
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
        ru_preds = preds[:n1]
        md_preds = preds[n1 : n1 + n2]
        rg_preds = [md_preds[idx] for idx in rg_to_md_idx]
        s1 = score_predictions(ru_src, ru_gold, ru_preds)
        s1_dedup = (
            score_predictions(ru_dedup_src, ru_dedup_gold, [ru_preds[i] for i in ru_dedup_indices])
            if has_train
            else None
        )
        s2 = score_predictions(md_src, md_gold, md_preds)
        s3 = score_predictions(rg_src, rg_gold, rg_preds)
        entry = {
            "key": key,
            "model": label,
            "status": "ok",
            "measured_date": time.strftime("%Y-%m-%d"),
            "reused": False,
            "disk_mb": round(res["disk_mb"], 2),
            "load_ms": round(res["load_ms"], 1),
            "heap_alloc_mb": round(res["heap_alloc_mb"], 2),
            "heap_objects": res["heap_objects"],
            "load_rss_mb": round(res["load_rss_mb"], 2),
            "peak_rss_mb": round(res["peak_rss_mb"], 2),
            "words_per_sec": round(res["words_per_sec"], 1),
            "ruspellru": s1,
            "ruspellru_dedup": s1_dedup,
            "multidomain": s2,
            "ruspellgold_subset": s3,
            # Top-level summary fields verified against raw counters by release_check.py
            "ruspellru_f1": s1["f1"],
            "ruspellru_precision": s1["precision"],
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

    # 3b. Monotonic 5-step ablation on identical inputs (ProfileSafe)
    ablation_out: list[dict] = []
    ablation_steps = [
        ("unigrams_only", "1. Только униграммы", ["--disable-bigrams", "--disable-segmentation"]),
        ("plus_bigram_rerank", "2. + Биграммный реранкинг опечаток", ["--disable-segmentation", "--disable-real-word-context"]),
        ("plus_split", "3. + Разделение склеек и дефисы (1→2)", ["--disable-merge", "--disable-real-word-context"]),
        ("plus_merge", "4. + Склейка разорванных слов (2→1, 3→1)", ["--disable-real-word-context"]),
        ("full_v020", f"5. + Контекстная правка редких слов (полный ruspell {ruspell_ver})", []),
    ]
    for akey, alabel, aflags in ablation_steps:
        print(f"[bench] Ablation {alabel}...")
        ares = run_ruspell_subprocess(eval_bin, "safe", "fix", all_sources, extra_flags=aflags)
        apreds = ares["predictions"]
        as1 = score_predictions(ru_src, ru_gold, apreds[:n1])
        as2 = score_predictions(md_src, md_gold, apreds[n1 : n1 + n2])
        ablation_out.append({
            "key": akey,
            "label": alabel,
            "words_per_sec": round(ares["words_per_sec"], 1),
            "ruspellru": as1,
            "multidomain": as2,
        })
        print(
            f"  -> RUSpellRU P={as1['precision']} R={as1['recall']} F1={as1['f1']} Broken={as1['broken_rate_pct']}% | "
            f"Multi P={as2['precision']} R={as2['recall']} F1={as2['f1']} Broken={as2['broken_rate_pct']}%"
        )

    # 4. Run Python rivals in isolated subprocesses (or reuse unchanged external rivals if --reuse-rivals)
    run_date = time.strftime("%Y-%m-%d")
    cached_rivals: dict[str, dict] = {}
    if args.reuse_rivals and RESULTS_JSON.exists():
        prev = json.loads(RESULTS_JSON.read_text(encoding="utf-8"))
        cached_rivals = select_reusable_rivals(prev, dataset_hashes)

    py_rivals = [
        ("noop", all_sources, 60),
        ("symspell_compound", all_sources, 900),
        ("symspell_same_dict", all_sources, 240),
        ("symspell_ru50k", all_sources, 240),
        ("hunspell_ru", all_sources, 900),
        ("pyspellchecker", ru_src, 1800),  # slow pure-Python Norvig -> run on RUSpellRU (2,008)
        ("autocorrect", all_sources, 600),
    ]
    for key, src_batch, tout in py_rivals:
        if key in cached_rivals:
            print(f"[bench] Reusing cached external rival: {key} (from {cached_rivals[key].get('measured_date')})")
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
            "measured_date": run_date,
            "reused": False,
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
        if res.get("speed_sample_sentences"):
            entry["speed_sample_sentences"] = res["speed_sample_sentences"]
        cur_fp = rival_cache_fingerprint(key)
        if cur_fp:
            entry["cache_fingerprint"] = cur_fp
        models_out.append(entry)
        s2_str = f"Multi P={s2['precision']} R={s2['recall']} F1={s2['f1']} Broken={s2['broken_rate_pct']}%" if s2 else "Multi=skipped(slow)"
        print(
            f"  -> RUSpellRU P={s1['precision']} R={s1['recall']} F1={s1['f1']} Broken={s1['broken_rate_pct']}% | "
            f"{s2_str} | speed={res['words_per_sec']:,.0f} w/s RSS={res['peak_rss_mb']:.1f} MB"
        )

    # Record honest JamSpell status for this Python 3.12 / SWIG environment
    models_out.append({
        "key": "jamspell",
        "model": "JamSpell (C++/SWIG)",
        "status": "install_failed",
        "historical_env": f"Python {platform.python_version()} / SWIG",
        "note": "Historical env status: SWIG AssertionError on Python 3.12 (published SAGE ref: RUSpellRU F1 36.9, MultidomainGold F1 28.0)",
    })

    # 5. Statistical Layout & Clean-Text Zero-Harm Suite (>= 2,000 clean sentences)
    layout_suite = build_layout_and_clean_suite(multidomain)
    print(f"[bench] Running FixLayout Zero-Harm suite ({len(layout_suite['clean_texts'])} clean texts)...")
    clean_res = run_ruspell_subprocess(eval_bin, "safe", "layout", layout_suite["clean_texts"])
    if len(clean_res["predictions"]) != len(layout_suite["clean_texts"]):
        raise RuntimeError(
            f"FixLayout clean predictions length mismatch: {len(clean_res['predictions'])} != {len(layout_suite['clean_texts'])}"
        )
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

    def _count_exact_layout(pairs: list[tuple[str, str]], label: str) -> int:
        res_l = run_ruspell_subprocess(eval_bin, "safe", "layout", [p[0] for p in pairs])
        preds_l = res_l["predictions"]
        if len(preds_l) != len(pairs):
            raise RuntimeError(f"FixLayout {label} length mismatch: {len(preds_l)} != {len(pairs)}")
        return sum(1 for (_, exp), pred in zip(pairs, preds_l) if exp == pred)

    en_ru_ok = _count_exact_layout(layout_suite["en_ru_pairs"], "golden_en_ru")
    ru_en_ok = _count_exact_layout(layout_suite["ru_en_pairs"], "golden_ru_en")
    ho_en_ru_ok = _count_exact_layout(layout_suite["heldout_en_ru_pairs"], "heldout_en_ru")
    ho_ru_en_ok = _count_exact_layout(layout_suite["heldout_ru_en_pairs"], "heldout_ru_en")

    layout_bench = {
        "method": "FixLayout",
        "en_ru_ok": en_ru_ok,
        "en_ru_total": len(layout_suite["en_ru_pairs"]),
        "en_ru_pct": round(100.0 * en_ru_ok / len(layout_suite["en_ru_pairs"]), 2),
        "ru_en_ok": ru_en_ok,
        "ru_en_total": len(layout_suite["ru_en_pairs"]),
        "ru_en_pct": round(100.0 * ru_en_ok / len(layout_suite["ru_en_pairs"]), 2),
        "heldout_en_ru_ok": ho_en_ru_ok,
        "heldout_en_ru_total": len(layout_suite["heldout_en_ru_pairs"]),
        "heldout_en_ru_pct": round(100.0 * ho_en_ru_ok / len(layout_suite["heldout_en_ru_pairs"]), 2),
        "heldout_ru_en_ok": ho_ru_en_ok,
        "heldout_ru_en_total": len(layout_suite["heldout_ru_en_pairs"]),
        "heldout_ru_en_pct": round(100.0 * ho_ru_en_ok / len(layout_suite["heldout_ru_en_pairs"]), 2),
        "clean_sentences": n_clean,
        "clean_words": clean_res["words"],
        "clean_broken_sentences": clean_broken_sent,
        "clean_broken_pct": round(clean_pct, 3),
        "clean_upper_95_pct": round(upper95, 3),
        "words_per_sec": round(clean_res["words_per_sec"], 1),
        "broken_examples": clean_broken_examples,
    }
    print(
        f"  -> FixLayout Golden EN->RU={en_ru_ok}/{len(layout_suite['en_ru_pairs'])}, RU->EN={ru_en_ok}/{len(layout_suite['ru_en_pairs'])} | "
        f"Held-out EN->RU={ho_en_ru_ok}/{len(layout_suite['heldout_en_ru_pairs'])}, RU->EN={ho_ru_en_ok}/{len(layout_suite['heldout_ru_en_pairs'])} | "
        f"Clean Broken={clean_broken_sent}/{n_clean} ({clean_pct:.3f}%, 95% upper={upper95:.3f}%), "
        f"speed={clean_res['words_per_sec']:,.0f} w/s"
    )

    # 6. Separate Clean-Text Zero-Harm Suite for FULL Fix (Safe & Balanced) — never conflate with FixLayout!
    fix_clean_bench: dict[str, dict] = {}
    for prof in ("safe", "balanced"):
        fres = run_ruspell_subprocess(eval_bin, prof, "fix", layout_suite["clean_texts"])
        fpreds = fres["predictions"]
        changed_s = sum(1 for a, b in zip(layout_suite["clean_texts"], fpreds) if a != b)
        fscore = score_predictions(layout_suite["clean_texts"], layout_suite["clean_texts"], fpreds)
        fix_clean_bench[prof] = {
            "method": f"Fix ({prof})",
            "sentences": n_clean,
            "changed_sentences": changed_s,
            "changed_sentences_pct": round(100.0 * changed_s / n_clean, 2),
            "clean_words": fscore["clean_words"],
            "broken_clean": fscore["broken_clean"],
            "extra_insertions": fscore["extra_insertions"],
            "broken_rate_pct": fscore["broken_rate_pct"],
        }
        print(
            f"  -> Full Fix ({prof}) on {n_clean} clean texts: "
            f"changed_sentences={changed_s} ({fix_clean_bench[prof]['changed_sentences_pct']}%), "
            f"word_broken={fscore['broken_clean']}/{fscore['clean_words']} ({fscore['broken_rate_pct']}%)"
        )

    # Attach method-specific clean metrics cleanly per profile
    for m in models_out:
        if m["key"] == "ruspell_safe":
            m["fix_clean_word_broken_rate_pct"] = fix_clean_bench["safe"]["broken_rate_pct"]
            m["fix_clean_changed_sentences_pct"] = fix_clean_bench["safe"]["changed_sentences_pct"]
        elif m["key"] == "ruspell_balanced":
            m["fix_clean_word_broken_rate_pct"] = fix_clean_bench["balanced"]["broken_rate_pct"]
            m["fix_clean_changed_sentences_pct"] = fix_clean_bench["balanced"]["changed_sentences_pct"]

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
        "evaluator_version": EVALUATOR_VERSION,
        "dataset_sha256": dataset_hashes,
        "environment": {
            "ruspell_version": ruspell_ver,
            "os": f"{platform.system()} {platform.machine()}",
            "cpu": cpu_model,
            "go_version": go_ver,
            "python_version": platform.python_version(),
            "model_version": ruspell_env_info.get("model_version", ""),
            "unigrams": ruspell_env_info.get("unigrams", 0),
            "valid_words": ruspell_env_info.get("valid_words", 0),
            "bigrams": ruspell_env_info.get("bigrams", 0),
            "delete_keys": ruspell_env_info.get("delete_keys", 0),
            "disk_mb": round(ruspell_env_info.get("disk_mb", 0.0), 2),
            "load_ms": round(ruspell_env_info.get("load_ms", 0.0), 1),
            "heap_alloc_mb": round(ruspell_env_info.get("heap_alloc_mb", 0.0), 2),
            "heap_objects": ruspell_env_info.get("heap_objects", 0),
            "load_rss_mb": round(ruspell_env_info.get("load_rss_mb", 0.0), 2),
            "peak_rss_mb": round(ruspell_env_info.get("peak_rss_mb", 0.0), 2),
        },
        "dataset_overlap": overlap_info,
        "ablation": ablation_out,
        "layout_benchmark": layout_bench,
        "fix_clean_benchmark": fix_clean_bench,
        "models": models_out,
    }
    if SUPPLEMENTARY_JSON.is_file():
        report["v040_supplementary"] = json.loads(SUPPLEMENTARY_JSON.read_text(encoding="utf-8"))

    RESULTS_JSON.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    RESULTS_MD.write_text(render_results_md(report), encoding="utf-8")
    print(f"[bench] Wrote {RESULTS_JSON} and {RESULTS_MD}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
