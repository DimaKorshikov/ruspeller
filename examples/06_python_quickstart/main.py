"""Example 06: Python ctypes quickstart (0 pip dependencies, strict version & ABI check)."""
from __future__ import annotations

import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
if str(ROOT / "python") not in sys.path:
    sys.path.insert(0, str(ROOT / "python"))

from ruspell import RuSpell  # noqa: E402


def main() -> None:
    with RuSpell(ROOT / "model", min_version="0.4.0", strict_version=True) as sp:
        info = sp.version_info()
        print(
            f"ruspell {info['library_version']} (ABI={info['abi_version']}, "
            f"model={info['model_version']}, bigrams={info['stats']['bigrams']})"
        )

        for text in (
            "ghbdtn, купитьтелефон и вообщем незнаю!",
            "лампа 60 ват и купить вату",
            "купить xiaomi bosch iphone и RTX-4070",
            "Пустая сума для хлеба висела на крюке.",
        ):
            print(f"{text} -> {sp.fix(text)}")

        sample = "🚀 Старт\nкупитьтелефон и в ме сте"
        res = sp.check(sample)
        print(f"Check corrected: {res.corrected!r}")
        for c in res.corrections:
            sliced = sample[c.pos : c.pos + c.len]
            print(
                f"  [{c.kind}] {c.word!r} -> {c.corrected!r} "
                f"(pos={c.pos}, len={c.len}, utf16_pos={c.utf16_pos}, slice={sliced!r})"
            )


if __name__ == "__main__":
    main()
