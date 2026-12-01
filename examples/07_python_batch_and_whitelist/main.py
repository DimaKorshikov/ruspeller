"""Example 07: High-throughput Python fix_batch, streaming fix_tsv, and zero-copy overlays."""
from __future__ import annotations

import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
if str(ROOT / "python") not in sys.path:
    sys.path.insert(0, str(ROOT / "python"))

from ruspell import RuSpell  # noqa: E402


def main() -> None:
    with RuSpell(ROOT / "model") as base:
        # Zero-copy overlays share the 42.5 MiB base model arenas in Go without duplicating RAM
        with base.with_whitelist(["макита", "сяоми"]).with_overrides({"ушм": "болгарка"}) as eng:
            queries = [
                "ghbdtn vbh",
                "купитьтелефон и ушм макита",
                "ктото ушел изза дождя",
                "в ме сте с кем нибудь",
                "лампа 60 ват и много фотографи",
            ]
            fixed = eng.fix_batch(queries, chunk_size=1024, workers=2)
            for src, dst in zip(queries, fixed):
                print(f"{src} -> {dst}")

            # Streaming pure-Go TSV processing (bounded memory, deterministic row order)
            with tempfile.TemporaryDirectory() as tmp:
                in_tsv = Path(tmp) / "queries.tsv"
                out_tsv = Path(tmp) / "fixed.tsv"
                in_tsv.write_text(
                    "1\tкупитьтелефон\n2\tушм макита\n3\tлампа 60 ват\n",
                    encoding="utf-8",
                )
                summary = eng.fix_tsv(in_tsv, out_tsv, col=1, workers=2)
                print(f"TSV processed: rows={summary['rows']}, changed={summary['changed']}")
                print(out_tsv.read_text(encoding="utf-8").strip())


if __name__ == "__main__":
    main()
