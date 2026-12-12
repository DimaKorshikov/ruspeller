"""Generate Light and Dark SVG charts for README.md from benchmarks/results.json.

Zero external dependencies (Python stdlib only). Follows the calm journal-watercolor
visual standard of the rulemma ecosystem. Writes:
  - assets/benchmark-light.svg
  - assets/benchmark-dark.svg
  - assets/pipeline-light.svg
  - assets/pipeline-dark.svg
"""
from __future__ import annotations

import html
import json
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
ASSETS = ROOT / "assets"
RESULTS_PATH = ROOT / "benchmarks/results.json"

THEMES = {
    "light": {
        "bg": "#FAF7F0",
        "card": "#FFFDF9",
        "border": "#E5DEC9",
        "grid": "#EFEADD",
        "ink": "#2E3538",
        "muted": "#6E7470",
        "accent": "#C46542",
        "accent_soft": "#F6E8E0",
        "blue": "#4E7B99",
        "blue_soft": "#E9F0F5",
        "green": "#4F7D63",
        "green_soft": "#E7F0EA",
        "warn": "#A84A32",
        "warn_soft": "#F9E6E1",
        "bar_other": "#DDD6C7",
        "bar_other_hi": "#B8B09E",
        "pill_bg": "#F2EDE1",
        "ref_line": "#8A8F8B",
    },
    "dark": {
        "bg": "#14171A",
        "card": "#1B1F23",
        "border": "#2F353B",
        "grid": "#24292E",
        "ink": "#E7E3DA",
        "muted": "#969B97",
        "accent": "#DF7E58",
        "accent_soft": "#332119",
        "blue": "#74A3C2",
        "blue_soft": "#1B2A35",
        "green": "#77B390",
        "green_soft": "#192B22",
        "warn": "#E07B67",
        "warn_soft": "#381F1B",
        "bar_other": "#30363C",
        "bar_other_hi": "#485058",
        "pill_bg": "#24292E",
        "ref_line": "#8E9490",
    },
}

FONT = "-apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif"
MONO = "ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace"


def esc(s: str) -> str:
    return html.escape(s, quote=True)


def fmt_int(n: int) -> str:
    return f"{n:,}".replace(",", " ")


def exact_prf(ds: dict) -> tuple[float, float, float, float]:
    """Compute unrounded (precision, recall, f1, broken_rate_pct) from raw counts to avoid double-rounding."""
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


def render_benchmark(theme_name: str, t: dict[str, str], results: dict) -> str:
    models = {m["key"]: m for m in results["models"] if m.get("status") == "ok"}
    env = results["environment"]
    ru_ver = env.get("ruspell_version", "0.1.0")
    ru = models["ruspell_safe"]

    order = [
        ("ruspell_safe", f"ruspell {ru_ver} (Safe, Go)", True),
        ("ruspell_balanced", f"ruspell {ru_ver} (Balanced, Go)", False),
        ("hunspell_ru", "Hunspell (spylls + ru_RU)", False),
        ("symspell_ru50k", "symspellpy 6.10 (ru_50k)", False),
        ("symspell_same_dict", "symspellpy 6.10 (словарь ruspell)", False),
        ("autocorrect", "autocorrect 2.6.1 (ru)", False),
        ("pyspellchecker", "pyspellchecker 0.9.1 (ru)", False),
        ("symspell_compound", "symspellpy LookupCompound", False),
        ("noop", "No-Op (оставить ввод)", False),
    ]
    rows = [(k, lbl, main, models[k]) for k, lbl, main in order if k in models]
    has_reused = any(bool(m.get("reused")) for _, _, _, m in rows)
    reused_dates = sorted(
        {str(m.get("measured_date") or "").strip() for _, _, _, m in rows if m.get("reused")} - {""}
    )

    W = 960
    row_h = 36
    hy = 92
    start_y = hy + 20
    H = start_y + len(rows) * row_h + (62 if has_reused else 46)

    pill_txt = f"Safe: Broken {exact_prf(ru['ruspellru'])[3]:.2f}% · {int(round(ru['words_per_sec']/1000.0))}k слов/с"

    out: list[str] = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img" aria-label="Сравнение ruspell с конкурентами на RUSpellRU и MultidomainGold">',
        f"<title>Бенчмарк ruspell {esc(ru_ver)} против прямых конкурентов: F1, Broken Rate, скорость и пик RSS</title>",
        f'<rect width="{W}" height="{H}" rx="14" fill="{t["bg"]}" stroke="{t["border"]}" stroke-width="1"/>',
        f'<text x="28" y="34" font-family="{FONT}" font-size="17.5" font-weight="700" fill="{t["ink"]}">Бенчмарк корректоров: F1 и порча чистых слов (Broken Rate)</text>',
        f'<text x="28" y="60" font-family="{FONT}" font-size="11.5" fill="{t["muted"]}">Отдельный процесс · Единый оценщик v2.0 · RUSpellRU (2 008) и MultidomainGold (4 107) · Go GOMAXPROCS=1</text>',
        f'<rect data-pill="1" x="676" y="15" width="260" height="26" rx="13" fill="{t["green_soft"]}" stroke="{t["green"]}" stroke-opacity="0.35"/>',
        f'<text x="806" y="32" text-anchor="middle" font-family="{FONT}" font-size="11.2" font-weight="700" fill="{t["green"]}">{esc(pill_txt)}</text>',
    ]

    # Column layout
    bar_x = 264
    bar_max_w = 270
    col_multi = 602
    col_broken = 708
    col_speed = 808
    col_rss = 898

    out.append(f'<text x="28" y="{hy}" font-family="{FONT}" font-size="10.8" font-weight="700" fill="{t["muted"]}">ДВИЖОК</text>')
    out.append(f'<text x="{bar_x}" y="{hy}" font-family="{FONT}" font-size="10.8" font-weight="700" fill="{t["muted"]}">RUSPELLRU F1 (чем выше, тем лучше)</text>')
    out.append(f'<text x="{col_multi}" y="{hy}" text-anchor="middle" font-family="{FONT}" font-size="10.8" font-weight="700" fill="{t["muted"]}">MULTI F1</text>')
    out.append(f'<text x="{col_broken}" y="{hy}" text-anchor="middle" font-family="{FONT}" font-size="10.8" font-weight="700" fill="{t["muted"]}">BROKEN *</text>')
    out.append(f'<text x="{col_speed}" y="{hy}" text-anchor="middle" font-family="{FONT}" font-size="10.8" font-weight="700" fill="{t["muted"]}">СЛОВ / С</text>')
    out.append(f'<text x="{col_rss}" y="{hy}" text-anchor="middle" font-family="{FONT}" font-size="10.8" font-weight="700" fill="{t["muted"]}">ПИК RSS</text>')
    out.append(f'<line x1="24" y1="{hy+10}" x2="{W-24}" y2="{hy+10}" stroke="{t["border"]}" stroke-width="1"/>')

    max_f1 = max(55.0, max(exact_prf(m["ruspellru"])[2] for _, _, _, m in rows) * 1.15)

    for idx, (key, label, is_main, m) in enumerate(rows):
        y = start_y + idx * row_h
        r1 = m["ruspellru"]
        r2 = m.get("multidomain")
        _, _, f1_1, broken = exact_prf(r1)
        f1_2 = exact_prf(r2)[2] if r2 else None
        wps = float(m["words_per_sec"])
        rss = float(m["peak_rss_mb"])

        if is_main:
            out.append(f'<rect x="20" y="{y-4}" width="{W-40}" height="{row_h-2}" rx="8" fill="{t["accent_soft"]}"/>')
        elif idx % 2 == 1:
            out.append(f'<rect x="20" y="{y-4}" width="{W-40}" height="{row_h-2}" rx="6" fill="{t["card"]}" fill-opacity="0.55"/>')

        name_col = t["accent"] if is_main else t["ink"]
        fw = "700" if is_main else "500"
        disp_label = f"{label} †" if m.get("reused") else label
        out.append(f'<text x="30" y="{y+18}" font-family="{FONT}" font-size="11.8" font-weight="{fw}" fill="{name_col}">{esc(disp_label)}</text>')

        # RUSpellRU F1 bar
        out.append(f'<rect x="{bar_x}" y="{y+5}" width="{bar_max_w}" height="18" rx="4" fill="{t["grid"]}"/>')
        bw = (f1_1 / max_f1) * bar_max_w if f1_1 > 0 else 0.0
        if bw > 0:
            bcol = t["accent"] if is_main else (t["blue"] if key == "ruspell_balanced" else t["bar_other_hi"])
            out.append(f'<rect x="{bar_x}" y="{y+5}" width="{max(4.0, bw):.1f}" height="18" rx="4" fill="{bcol}"/>')
        f1_txt = f"{f1_1:.1f}%"
        if bw > 64:
            out.append(f'<text x="{bar_x+bw-8:.1f}" y="{y+17.5}" text-anchor="end" font-family="{MONO}" font-size="10.5" font-weight="700" fill="#FFFFFF">{f1_txt}</text>')
        else:
            out.append(f'<text x="{bar_x+bw+8:.1f}" y="{y+17.5}" text-anchor="start" font-family="{MONO}" font-size="10.5" font-weight="600" fill="{t["ink"]}">{f1_txt}</text>')

        # MultidomainGold F1
        m_txt = f"{f1_2:.1f}%" if f1_2 is not None else "—"
        m_col = t["accent"] if is_main else (t["blue"] if key == "ruspell_balanced" else t["ink"])
        out.append(f'<text x="{col_multi}" y="{y+18}" text-anchor="middle" font-family="{MONO}" font-size="11" font-weight="{fw}" fill="{m_col}">{m_txt}</text>')

        # Broken Rate pill (Zero-Harm highlight!)
        if broken < 0.5:
            b_bg, b_fg = t["green_soft"], t["green"]
        elif broken < 2.0:
            b_bg, b_fg = t["pill_bg"], t["ink"]
        else:
            b_bg, b_fg = t["warn_soft"], t["warn"]
        out.append(f'<rect x="{col_broken-34}" y="{y+3}" width="68" height="22" rx="11" fill="{b_bg}"/>')
        out.append(f'<text x="{col_broken}" y="{y+17.5}" text-anchor="middle" font-family="{MONO}" font-size="10.5" font-weight="700" fill="{b_fg}">{broken:.2f}%</text>')

        # Speed
        if key == "noop":
            sp_txt = "—"
        elif wps >= 10000:
            sp_txt = f"{int(round(wps/1000.0))}k"
        elif wps >= 1000:
            sp_txt = f"{wps/1000.0:.1f}k"
        else:
            sp_txt = f"{int(round(wps))}"
        sp_col = t["accent"] if is_main else t["ink"]
        out.append(f'<text x="{col_speed}" y="{y+18}" text-anchor="middle" font-family="{MONO}" font-size="10.8" font-weight="{fw}" fill="{sp_col}">{sp_txt}</text>')

        # Peak RSS
        rss_txt = f"{rss:.0f} МиБ" if rss >= 100 else f"{rss:.1f} МиБ"
        rss_col = t["accent"] if is_main else (t["muted"] if rss > 110 else t["ink"])
        out.append(f'<text x="{col_rss}" y="{y+18}" text-anchor="middle" font-family="{MONO}" font-size="10.8" font-weight="{fw}" fill="{rss_col}">{rss_txt}</text>')

    fy = H - (32 if has_reused else 16)
    out.append(
        f'<text x="28" y="{fy}" font-family="{FONT}" font-size="9.8" fill="{t["muted"]}">'
        f'*Broken Rate — порча чистых слов на RUSpellRU (&lt; 0.5%). '
        f'RSS ruspell после загрузки: {env["load_rss_mb"]:.1f} МиБ (Heap {env["heap_alloc_mb"]:.1f} МиБ). '
        f'JamSpell: отказ SWIG на Python 3.12.</text>'
    )
    if has_reused:
        dates_s = ", ".join(reused_dates) if reused_dates else "предыдущего прогона"
        req_fp = {
            "noop": ("python",),
            "symspell_ru50k": ("package", "dict_sha256"),
            "hunspell_ru": ("package", "aff_sha256", "dic_sha256"),
            "pyspellchecker": ("package", "dict_sha256"),
            "autocorrect": ("package", "dict_sha256"),
        }
        all_fp_ok = all(
            isinstance(m.get("cache_fingerprint"), dict)
            and k in req_fp
            and all(isinstance(m["cache_fingerprint"].get(rk), str) and bool(m["cache_fingerprint"][rk]) for rk in req_fp[k])
            for k, _, _, m in rows
            if m.get("reused")
        )
        scope_txt = (
            "версии и SHA-256 словарей/наборов проверены"
            if all_fp_ok
            else "проверен SHA-256 наборов, без ист. хеша словарей"
        )
        out.append(
            f'<text x="28" y="{fy + 16}" font-family="{FONT}" font-size="9.5" fill="{t["muted"]}">'
            f'† Перенесено с {esc(dates_s)} (--reuse-rivals, {scope_txt}); '
            f'свежие: {esc(str(results.get("date", "")))}. Скорости не синхронны.</text>'
        )
    out.append("</svg>")
    return "\n".join(out) + "\n"


def render_pipeline(theme_name: str, t: dict[str, str], results: dict) -> str:
    env = results["environment"]
    ru_ver = env.get("ruspell_version", "0.1.0")
    layout = results["layout_benchmark"]
    models = {m["key"]: m for m in results["models"] if m.get("status") == "ok"}
    ru = models["ruspell_safe"]
    _, _, ru_f1_1, ru_brk_1 = exact_prf(ru["ruspellru"])
    _, _, ru_f1_2, _ = exact_prf(ru["multidomain"])

    W, H = 960, 326
    out: list[str] = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img" aria-label="Архитектура конвейера ruspell {esc(ru_ver)}">',
        f"<title>Архитектура конвейера ruspell {esc(ru_ver)}: Zero-Harm защита, раскладка EN↔RU, байтовая арена SymSpell и Noisy Channel</title>",
        f'<rect width="{W}" height="{H}" rx="14" fill="{t["bg"]}" stroke="{t["border"]}" stroke-width="1"/>',
        f'<text x="28" y="34" font-family="{FONT}" font-size="17.5" font-weight="700" fill="{t["ink"]}">Архитектура конвейера ruspell {esc(ru_ver)}</text>',
        f'<text x="28" y="58" font-family="{FONT}" font-size="11.5" fill="{t["muted"]}">Корректор опечаток, склеек и раскладки по принципу «не навреди» на чистом Go (stdlib)</text>',
        f'<rect data-pill="1" x="720" y="15" width="216" height="26" rx="13" fill="{t["blue_soft"]}" stroke="{t["blue"]}" stroke-opacity="0.35"/>',
        f'<text x="828" y="32" text-anchor="middle" font-family="{FONT}" font-size="11.5" font-weight="700" fill="{t["blue"]}">0 зависимостей · 0 GC pointers</text>',
    ]

    cy, ch = 80, 156
    cw = 204
    gap = 32
    xs = [24 + i * (cw + gap) for i in range(4)]

    val_m = env["valid_words"] / 1_000_000.0
    uni_k = int(round(env["unigrams"] / 1000.0))
    bi_k = int(round(env.get("bigrams", 0) / 1000.0))

    stages = [
        (
            "01 · ЗАЩИТА СЛОВ",
            "Защитный слой",
            t["green"],
            t["green_soft"],
            [
                ("Техтокены и URL", "RTX-4070 · 256гб · #тег"),
                ("Словарь форм", f"{val_m:.2f}M чистых форм RU"),
                ("Имена и бренды", "TitleCase · Whitelist"),
            ],
        ),
        (
            "02 · РАСКЛАДКА",
            "EN↔RU + фразы",
            t["blue"],
            t["blue_soft"],
            [
                ("EN→RU + знаки", "gj;fkeqcnf → пожалуйста"),
                ("RU→EN (безоп.)", "руддщ → hello · знерщт"),
                ("Защита брендов", "xiaomi · bosch · Nettrader."),
            ],
        ),
        (
            "03 · СЕГМЕНТАЦИЯ",
            "Склейки и разрывы",
            t["accent"],
            t["accent_soft"],
            [
                ("Разделение 1→2", "купитьтелефон · вообщем"),
                ("Дефисы по базе", "ктото → кто-то · из-за"),
                ("Склейка 2→1 / 3→1", "в ме сте → вместе"),
            ],
        ),
        (
            "04 · КОНТЕКСТ",
            "SymSpell + биграммы",
            t["muted"],
            t["pill_bg"],
            [
                ("Индекс удалений", f"{uni_k}k униграмм · Bloom O(1)"),
                ("Биграммы 48-bit", f"{bi_k}k пар · 2.75 МиБ RAM"),
                ("Контекст и CLI", "60 ват → ватт · --workers N"),
            ],
        ),
    ]

    for idx, (step_lbl, heading, col, soft, srows) in enumerate(stages):
        x = xs[idx]
        out.append(f'<rect x="{x}" y="{cy}" width="{cw}" height="{ch}" rx="11" fill="{t["card"]}" stroke="{t["border"]}" stroke-width="1"/>')
        out.append(f'<rect x="{x+1}" y="{cy+1}" width="{cw-2}" height="32" rx="10" fill="{soft}"/>')
        out.append(f'<rect x="{x+1}" y="{cy+22}" width="{cw-2}" height="11" fill="{soft}"/>')
        out.append(f'<line x1="{x}" y1="{cy+33}" x2="{x+cw}" y2="{cy+33}" stroke="{t["border"]}" stroke-width="0.8"/>')
        out.append(f'<text x="{x+12}" y="{cy+21}" font-family="{MONO}" font-size="10" font-weight="700" fill="{col}">{esc(step_lbl)}</text>')
        out.append(f'<text x="{x+12}" y="{cy+52}" font-family="{FONT}" font-size="13" font-weight="700" fill="{t["ink"]}">{esc(heading)}</text>')

        ry = cy + 73
        for k, v in srows:
            out.append(f'<circle cx="{x+16}" cy="{ry-3}" r="2.3" fill="{col}"/>')
            out.append(f'<text x="{x+25}" y="{ry}" font-family="{FONT}" font-size="10.8" font-weight="600" fill="{t["ink"]}">{esc(k)}</text>')
            out.append(f'<text x="{x+25}" y="{ry+13}" font-family="{MONO}" font-size="9.4" fill="{t["muted"]}">{esc(v)}</text>')
            ry += 29

        if idx < 3:
            ax1 = x + cw + 4
            ax2 = xs[idx + 1] - 6
            ay = cy + ch / 2.0
            out.append(f'<line x1="{ax1}" y1="{ay:.1f}" x2="{ax2-4}" y2="{ay:.1f}" stroke="{t["ref_line"]}" stroke-width="1.6"/>')
            out.append(f'<polygon points="{ax2},{ay:.1f} {ax2-7},{ay-4.5:.1f} {ax2-7},{ay+4.5:.1f}" fill="{t["ref_line"]}"/>')

    # Bottom strip: 3 live measured KPI cards
    by, bh = 254, 52
    tw = 294
    tgap = 15
    targets = [
        (
            f"Модель {env['model_version']} (65k / {bi_k}k)",
            f"{env['disk_mb']:.2f} МиБ диск · {env['load_rss_mb']:.1f} МиБ RSS · {env['heap_alloc_mb']:.1f} МиБ Heap",
            t["accent"],
        ),
        (
            "Защита чистых слов (Safe)",
            f"Broken {ru_brk_1:.2f}% · Раскладка {layout['clean_broken_pct']:.2f}% ({fmt_int(layout['clean_sentences'])} стр.)",
            t["green"],
        ),
        (
            "Качество и скорость (1 поток)",
            f"F1 {ru_f1_1:.1f}% / {ru_f1_2:.1f}% · {fmt_int(int(round(ru['words_per_sec'])))} слов/с",
            t["blue"],
        ),
    ]
    for i, (name, meta, col) in enumerate(targets):
        tx = 24 + i * (tw + tgap)
        out.append(f'<rect x="{tx}" y="{by}" width="{tw}" height="{bh}" rx="9" fill="{t["card"]}" stroke="{t["border"]}" stroke-width="1"/>')
        out.append(f'<rect x="{tx}" y="{by+10}" width="3.5" height="{bh-20}" rx="2" fill="{col}"/>')
        out.append(f'<text x="{tx+14}" y="{by+22}" font-family="{FONT}" font-size="11.5" font-weight="700" fill="{col}">{esc(name)}</text>')
        out.append(f'<text x="{tx+14}" y="{by+40}" font-family="{MONO}" font-size="9.6" fill="{t["muted"]}">{esc(meta)}</text>')

    out.append("</svg>")
    return "\n".join(out) + "\n"


def main() -> int:
    ASSETS.mkdir(parents=True, exist_ok=True)
    results = json.loads(RESULTS_PATH.read_text(encoding="utf-8"))
    for name, palette in THEMES.items():
        (ASSETS / f"benchmark-{name}.svg").write_text(
            render_benchmark(name, palette, results), encoding="utf-8"
        )
        (ASSETS / f"pipeline-{name}.svg").write_text(
            render_pipeline(name, palette, results), encoding="utf-8"
        )
    print(f"[charts] Generated 4 Light/Dark SVG charts in {ASSETS}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
