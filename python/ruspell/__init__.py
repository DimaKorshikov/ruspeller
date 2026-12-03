"""ruspell — precision-first (Zero-Harm) Russian spellchecker, layout fixer, and segmenter."""
from ._native import (
    EXPECTED_ABI_VERSION as ABI_VERSION,
    RuSpellError,
    RuSpellVersionError,
    check_fork_safety,
    find_model_dir,
    find_shared_library,
)
from .client import (
    DEFAULT_FIX_BATCH_CHUNK_SIZE,
    DEFAULT_LAYOUT_BATCH_CHUNK_SIZE,
    MODEL_SCHEMA_VERSION,
    Candidate,
    CheckResult,
    Correction,
    RuSpell,
)

__version__ = "0.4.3"

__all__ = [
    "__version__",
    "ABI_VERSION",
    "MODEL_SCHEMA_VERSION",
    "DEFAULT_FIX_BATCH_CHUNK_SIZE",
    "DEFAULT_LAYOUT_BATCH_CHUNK_SIZE",
    "RuSpell",
    "CheckResult",
    "Correction",
    "Candidate",
    "RuSpellError",
    "RuSpellVersionError",
    "check_fork_safety",
    "find_model_dir",
    "find_shared_library",
]
